package skills

const (
	Builtin = "builtin"
	Shared  = "shared"
)

type Version struct {
	Name     string `json:"name"`
	Revision int64  `json:"revision"`
	Digest   string `json:"digest"`
}

type SharedManifest struct {
	Shared  []Version `json:"shared"`
	Removed []Version `json:"removed,omitempty"`
}

type Manifest struct {
	Builtin Version `json:"builtin"`
	SharedManifest
}

type SyncManifest struct {
	Builtin Version                   `json:"builtin"`
	Bots    map[string]SharedManifest `json:"bots"`
}

type Selector struct {
	Kind     string `json:"kind"`
	AgentID  string `json:"agent_id,omitempty"`
	Name     string `json:"name,omitempty"`
	Revision int64  `json:"revision,omitempty"`
	Digest   string `json:"digest,omitempty"`
}
