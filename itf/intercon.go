package itf

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/mdzio/go-hmccu/v2/itf/binrpc"
	"github.com/mdzio/go-hmccu/v2/itf/xmlrpc"
)

const (
	// default CCU RPC path
	rpcPath = "/RPC2"
)

var iLog = slog.With("component", "itf-intercon")

// Type is the type of a CCU interface (BidCos-RF, HmIP-RF, ...).
type Type int

// Predefined CCU interface types.
const (
	// CCU1 or CCU2/3 with HMW-LGW
	BidCosWired Type = iota
	// CCU1/2/3, RaspberryMatic with RF module or HM-LGW
	BidCosRF
	// CCU1
	System
	// CCU2/3, RaspberryMatic with RF module
	HmIPRF
	// CCU2/3, RaspberryMatic with RF module
	VirtualDevices
	// CUxD add on
	CUxD
	// Haus-Bus.de add on
	HausBusDe
)

var (
	typeStr = []string{
		BidCosWired:    "BidCosWired",
		BidCosRF:       "BidCosRF",
		System:         "System",
		HmIPRF:         "HmIPRF",
		VirtualDevices: "VirtualDevices",
		CUxD:           "CUxD",
		HausBusDe:      "HausBusDe",
	}
	errInvalidItfType = errors.New("Invalid interface type identifier (expected: BidCosWired, BidCosRF, System, HmIPRF, VirtualDevices, CUxD, HausBusDe)")
	errMissingItfType = errors.New("At least one interface type must be specified")
)

// String implements the Stringer interface.
func (t Type) String() string {
	return typeStr[t]
}

// Set implements flag.Value interface.
func (t *Type) Set(value string) error {
	for idx, str := range typeStr {
		if strings.EqualFold(value, str) {
			*t = Type(idx)
			return nil
		}
	}
	return errInvalidItfType
}

// MarshalText implements TextUnmarshaler (for e.g. JSON encoding). For the
// method to be found by the JSON encoder, use a value receiver.
func (t Type) MarshalText() ([]byte, error) {
	return []byte(t.String()), nil
}

// UnmarshalText implements TextMarshaler (for e.g. JSON decoding).
func (t *Type) UnmarshalText(text []byte) error {
	return t.Set(string(text))
}

// Types is a list of CCU interface types.
type Types []Type

func (it *Types) String() string {
	s := make([]string, len(*it))
	for i, e := range *it {
		s[i] = e.String()
	}
	return strings.Join(s, ",")
}

// Set implements flag.Value interface.
func (it *Types) Set(value string) error {
	*it = nil
	for _, e := range strings.Split(value, ",") {
		if e == "" {
			continue
		}
		var t Type
		if err := t.Set(e); err != nil {
			return err
		}
		*it = append(*it, t)
	}
	if len(*it) == 0 {
		return errMissingItfType
	}
	return nil
}

// config holds the configuration of a CCU interface.
type config struct {
	reGaHssID string
	path      string
	port      int
	cuxd      bool
}

var (
	// configs holds the configurations of all CCU interfaces.
	configs = []config{
		BidCosWired:    {"BidCos-Wired", "", 2000, false},
		BidCosRF:       {"BidCos-RF", "", 2001, false},
		System:         {"System", "", 2002, false},
		HmIPRF:         {"HmIP-RF", "", 2010, false},
		VirtualDevices: {"VirtualDevices", "/groups", 9292, false},
		CUxD:           {"CUxD", "", 8701, true},
		HausBusDe:      {"HausBusDe", "", 8766, false},
	}
)

// Interconnector gives access to the CCU data model and current data point
// values.
type Interconnector struct {
	CCUAddr          string
	Types            Types
	UseInternalPorts bool
	IDPrefix         string
	ServeErr         chan<- error
	// additional interface processes (e.g. add-ons), connected via XML-RPC
	CustomInterfaces []CustomInterface
	// for callbacks from CCU interface processes
	HostAddr   string
	ServerURL  string
	XMLRPCPort int
	BINRPCPort int
	// the Logiclayer receives the callbacks
	LogicLayer LogicLayer

	clients      map[string]*RegisteredClient
	binrpcServer *binrpc.Server
}

// Start connects to the CCU and starts querying model and values. An additional
// handler for XMLRPC ist registered at the DefaultServeMux.
func (i *Interconnector) Start() {
	// validate custom interfaces before starting anything
	if err := ValidateCustomInterfaces(i.CustomInterfaces); err != nil {
		// signal error, do not block
		go func() { i.ServeErr <- err }()
		return
	}

	// HM RPC dispatcher
	dispatcher := NewDispatcher()
	dispatcher.AddLogicLayer(i)

	// start BIN-RPC server
	binrpcServer := &binrpc.Server{
		Dispatcher: dispatcher,
		Addr:       ":" + strconv.Itoa(i.BINRPCPort),
		ServeErr:   i.ServeErr,
	}
	err := binrpcServer.Start()
	if err != nil {
		// signal error, do not block
		go func() { i.ServeErr <- err }()
		return
	}
	i.binrpcServer = binrpcServer

	// register XML-RPC handler at the HTTP server
	httpHandler := &xmlrpc.Handler{Dispatcher: dispatcher}
	http.Handle(rpcPath, httpHandler)

	// create interface clients
	i.clients = make(map[string]*RegisteredClient)
	for _, itfType := range i.Types {
		cfg := configs[itfType]
		port := cfg.port
		if i.UseInternalPorts && (itfType == BidCosWired || itfType == BidCosRF || itfType == HmIPRF || itfType == VirtualDevices) {
			port += 30000
		}
		addr := i.CCUAddr + ":" + strconv.Itoa(port) + cfg.path
		i.addClient(addr, cfg.reGaHssID, cfg.cuxd)
	}
	for _, c := range i.CustomInterfaces {
		i.addClient(c.Endpoint(i.CCUAddr), c.Name, false)
	}

	// register at the CCU interfaces
	for _, c := range i.clients {
		c.Start()
		// simulate NewDevices callback for CUxD
		if c.ReGaHssID == configs[int(CUxD)].reGaHssID {
			devices, err := c.ListDevices()
			if err != nil {
				iLog.Error("List devices failed on CUxD", "error", err)
				continue
			}
			err = i.NewDevices(c.RegistrationID, devices)
			if err != nil {
				iLog.Error("Callback for new devices failed", "error", err)
			}
		}
	}
}

// addClient creates a client for a CCU interface process. addr has the format
// host:port[/path].
func (i *Interconnector) addClient(addr, reGaHssID string, cuxd bool) {
	iLog.Info("Creating interface client", "address", addr, "reGaHssId", reGaHssID)

	// CUXD BIN-RPC or standard XML-RPC?
	var caller xmlrpc.Caller
	var regAddr, regID string
	if cuxd {
		// create BIN-RPC client
		caller = &binrpc.Client{Addr: addr}
		regAddr = "xmlrpc_bin://" + i.HostAddr + ":" + strconv.Itoa(i.BINRPCPort)
		regID = reGaHssID // ID can not be customized with CUxD
	} else {
		// create standard XML-RPC client
		caller = &xmlrpc.Client{Addr: addr}
		regAddr = "http://" + i.HostAddr + ":" + strconv.Itoa(i.XMLRPCPort) + rpcPath
		regID = i.IDPrefix + reGaHssID
	}

	// create client
	cln := &DeviceLayerClient{
		Name:   addr,
		Caller: caller,
	}
	itf := &RegisteredClient{
		DeviceLayerClient: cln,
		RegistrationURL:   regAddr,
		RegistrationID:    regID,
		ReGaHssID:         reGaHssID,
	}
	itf.Setup()
	i.clients[regID] = itf
}

// Stop disconnects from the CCU and releases ressources.
func (i *Interconnector) Stop() {
	// stop interface clients
	for _, itfClient := range i.clients {
		itfClient.Stop()
	}

	// stop BIN-RPC server, if started
	if i.binrpcServer != nil {
		i.binrpcServer.Stop()
	}

	// A registered handler at the http.ServeMux can not be unregistered.
}

// Client returns the specified interface client.
func (i *Interconnector) Client(regID string) (*RegisteredClient, error) {
	cln, ok := i.clients[regID]
	if !ok {
		return nil, errors.New("Unknown interface client ID: " + regID)
	}
	return cln, nil
}

func (i *Interconnector) callbackReceived(interfaceID string) {
	itf, ok := i.clients[interfaceID]
	if !ok {
		iLog.Warn("Callback received for unknown interface ID", "interfaceId", interfaceID)
		return
	}
	itf.CallbackReceived()
}

// Event implements interface hmccu.Receiver.
func (i *Interconnector) Event(interfaceID, address, valueKey string, value interface{}) error {
	i.callbackReceived(interfaceID)

	// discard pong event
	if valueKey == "PONG" && strings.HasPrefix(address, "CENTRAL") {
		iLog.Debug("Discarding PONG event")
		return nil
	}

	// forward
	return i.LogicLayer.Event(interfaceID, address, valueKey, value)
}

// NewDevices implements interface hmccu.Receiver.
func (i *Interconnector) NewDevices(interfaceID string, devDescriptions []*DeviceDescription) error {
	i.callbackReceived(interfaceID)

	// forward
	return i.LogicLayer.NewDevices(interfaceID, devDescriptions)
}

// DeleteDevices implements interface hmccu.Receiver.
func (i *Interconnector) DeleteDevices(interfaceID string, addresses []string) error {
	i.callbackReceived(interfaceID)

	// forward
	return i.LogicLayer.DeleteDevices(interfaceID, addresses)
}

// UpdateDevice implements interface hmccu.Receiver.
func (i *Interconnector) UpdateDevice(interfaceID, address string, hint int) error {
	i.callbackReceived(interfaceID)

	// forward
	return i.LogicLayer.UpdateDevice(interfaceID, address, hint)
}

// ReplaceDevice implements interface hmccu.Receiver.
func (i *Interconnector) ReplaceDevice(interfaceID, oldDeviceAddress, newDeviceAddress string) error {
	i.callbackReceived(interfaceID)

	// forward
	return i.LogicLayer.ReplaceDevice(interfaceID, oldDeviceAddress, newDeviceAddress)
}

// ReaddedDevice implements interface hmccu.Receiver.
func (i *Interconnector) ReaddedDevice(interfaceID string, deletedAddresses []string) error {
	i.callbackReceived(interfaceID)

	// forward
	return i.LogicLayer.ReaddedDevice(interfaceID, deletedAddresses)
}
