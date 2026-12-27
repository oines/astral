package schema

// ComputerRegistration describes a permanent Computer before its first connection.
// OS and Arch are optional initial metadata, refreshed by the authenticated Daemon.
type ComputerRegistration struct {
	Name, ServerURL              string
	OS, Arch                     string
	Container, EnableComputerAPI bool
}

// ComputerCredentials is the private JSON configuration of one Daemon.
type ComputerCredentials struct {
	ServerURL  string `json:"server_url"`
	ServerPin  string `json:"server_pin"`
	ComputerID string `json:"computer_id"`
	Token      string `json:"token"`
	Temporary  bool   `json:"temporary,omitempty"`
}
