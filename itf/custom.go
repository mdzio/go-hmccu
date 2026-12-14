package itf

import (
	"fmt"
	"strings"
)

// CustomInterface describes an additional CCU interface process that is not
// one of the predefined types, e.g. an add-on that provides its own XML-RPC
// interface and is registered in the InterfacesList.xml of the CCU.
type CustomInterface struct {
	// Name of the interface as known by the ReGaHss (name in the
	// InterfacesList.xml, e.g. vlx-klf200).
	Name string
	// Host name or IP address of the interface process. If empty, the CCU
	// address of the Interconnector is used.
	Address string
	// TCP port of the XML-RPC server of the interface process.
	Port int
	// Optional HTTP path of the XML-RPC endpoint (e.g. /RPC2).
	Path string
}

// Endpoint returns the address of the XML-RPC endpoint without protocol
// (host:port/path).
func (c CustomInterface) Endpoint(defaultAddr string) string {
	addr := c.Address
	if addr == "" {
		addr = defaultAddr
	}
	return fmt.Sprintf("%s:%d%s", addr, c.Port, c.Path)
}

// Validate checks the configuration of the custom interface.
func (c CustomInterface) Validate() error {
	if c.Name == "" {
		return fmt.Errorf("Custom interface: name missing")
	}
	for _, r := range c.Name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return fmt.Errorf("Custom interface %s: name contains invalid characters (allowed: A-Z, a-z, 0-9, -, _, .)", c.Name)
		}
	}
	for _, cfg := range configs {
		if strings.EqualFold(c.Name, cfg.reGaHssID) {
			return fmt.Errorf("Custom interface %s: name is reserved for a predefined interface", c.Name)
		}
	}
	if strings.ContainsAny(c.Address, "/ \t\r\n") {
		return fmt.Errorf("Custom interface %s: address must be a host name or IP address without protocol, port or path", c.Name)
	}
	if strings.Contains(c.Address, ":") && !(strings.HasPrefix(c.Address, "[") && strings.HasSuffix(c.Address, "]")) {
		return fmt.Errorf("Custom interface %s: IPv6 addresses must be enclosed in brackets, the port is configured separately", c.Name)
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("Custom interface %s: port %d out of range 1-65535", c.Name, c.Port)
	}
	if c.Path != "" && (!strings.HasPrefix(c.Path, "/") || strings.ContainsAny(c.Path, " \t\r\n?#")) {
		return fmt.Errorf("Custom interface %s: path must start with / and must not contain spaces, ? or #", c.Name)
	}
	return nil
}

// ValidateCustomInterfaces checks all custom interfaces and rejects duplicate
// names.
func ValidateCustomInterfaces(cs []CustomInterface) error {
	names := make(map[string]bool)
	for _, c := range cs {
		if err := c.Validate(); err != nil {
			return err
		}
		key := strings.ToLower(c.Name)
		if names[key] {
			return fmt.Errorf("Custom interface %s: duplicate name", c.Name)
		}
		names[key] = true
	}
	return nil
}
