package itf

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCustomInterfaceValidate(t *testing.T) {
	valid := CustomInterface{Name: "vlx-klf200", Port: 18766}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []CustomInterface{
		{Name: "vlx-klf200", Address: "[::1]", Port: 18766, Path: "/RPC2"},
		{Name: "My_Addon.1", Address: "192.168.0.10", Port: 1},
	} {
		if err := c.Validate(); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
	for _, c := range []CustomInterface{
		{Port: 18766},
		{Name: "vlx klf200", Port: 18766},
		{Name: "HmIP-RF", Port: 18766},
		{Name: "virtualdevices", Port: 18766},
		{Name: "vlx-klf200", Port: 0},
		{Name: "vlx-klf200", Port: 65536},
		{Name: "vlx-klf200", Address: "http://127.0.0.1", Port: 18766},
		{Name: "vlx-klf200", Address: "::1", Port: 18766},
		{Name: "vlx-klf200", Port: 18766, Path: "RPC2"},
		{Name: "vlx-klf200", Port: 18766, Path: "/RPC2?x"},
	} {
		if err := c.Validate(); err == nil {
			t.Errorf("accepted invalid custom interface %+v", c)
		}
	}
	if err := ValidateCustomInterfaces([]CustomInterface{valid, {Name: "VLX-KLF200", Port: 1}}); err == nil {
		t.Error("accepted duplicate custom interface names")
	}
}

func TestCustomInterfaceEndpoint(t *testing.T) {
	c := CustomInterface{Name: "vlx-klf200", Port: 18766}
	if got := c.Endpoint("127.0.0.1"); got != "127.0.0.1:18766" {
		t.Error(got)
	}
	c.Address, c.Path = "[::1]", "/RPC2"
	if got := c.Endpoint("127.0.0.1"); got != "[::1]:18766/RPC2" {
		t.Error(got)
	}
}

func TestInterconnectorRegistersAtCustomInterface(t *testing.T) {
	var mtx sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mtx.Lock()
		calls = append(calls, r.URL.Path+" "+string(body))
		mtx.Unlock()
		w.Header().Set("Content-Type", "text/xml")
		io.WriteString(w, `<?xml version="1.0"?><methodResponse><params><param><value></value></param></params></methodResponse>`)
	}))
	defer srv.Close()
	host, port := splitTestServer(t, srv.URL)

	serveErr := make(chan error, 1)
	i := &Interconnector{
		CCUAddr:          "unused.invalid",
		IDPrefix:         "CCU-Jack-",
		ServeErr:         serveErr,
		HostAddr:         "192.0.2.1",
		XMLRPCPort:       2121,
		BINRPCPort:       0,
		CustomInterfaces: []CustomInterface{{Name: "vlx-klf200", Address: host, Port: port, Path: "/RPC2"}},
	}
	i.Start()
	cln, err := i.Client("CCU-Jack-vlx-klf200")
	if err != nil {
		t.Fatal(err)
	}
	if cln.ReGaHssID != "vlx-klf200" || cln.RegistrationURL != "http://192.0.2.1:2121/RPC2" {
		t.Fatalf("unexpected client: %+v", cln)
	}

	// registration happens after the startup delay
	deadline := time.Now().Add(startupDelay + 5*time.Second)
	for {
		mtx.Lock()
		n := len(calls)
		mtx.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	i.Stop()
	select {
	case err := <-serveErr:
		t.Fatal(err)
	default:
	}

	mtx.Lock()
	defer mtx.Unlock()
	if len(calls) < 2 {
		t.Fatalf("expected registration and deregistration calls, got %q", calls)
	}
	// both use method init; deregistration omits the interface ID
	for _, call := range calls[:2] {
		if !strings.HasPrefix(call, "/RPC2 ") || !strings.Contains(call, "<methodName>init</methodName>") ||
			!strings.Contains(call, "http://192.0.2.1:2121/RPC2") {
			t.Errorf("unexpected call: %s", call)
		}
	}
	if !strings.Contains(calls[0], "CCU-Jack-vlx-klf200") {
		t.Errorf("registration without interface ID: %s", calls[0])
	}
	if strings.Contains(calls[1], "CCU-Jack-vlx-klf200") {
		t.Errorf("deregistration with interface ID: %s", calls[1])
	}
}

func TestInterconnectorRejectsInvalidCustomInterface(t *testing.T) {
	serveErr := make(chan error, 1)
	i := &Interconnector{ServeErr: serveErr, CustomInterfaces: []CustomInterface{{Name: "HmIP-RF", Port: 1}}}
	i.Start()
	select {
	case err := <-serveErr:
		if !strings.Contains(err.Error(), "reserved") {
			t.Error(err)
		}
	case <-time.After(time.Second):
		t.Fatal("invalid custom interface was not reported")
	}
	if len(i.clients) != 0 {
		t.Error("clients created despite invalid configuration")
	}
}

func splitTestServer(t *testing.T, url string) (string, int) {
	t.Helper()
	hostPort := strings.TrimPrefix(url, "http://")
	idx := strings.LastIndex(hostPort, ":")
	var port int
	for _, r := range hostPort[idx+1:] {
		port = port*10 + int(r-'0')
	}
	return hostPort[:idx], port
}
