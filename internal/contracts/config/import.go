package config

// ImportRequest names a built-in or an accepted project definition.
// Overwrite maps kind:name to the destination hash shown in the preview.
type ImportRequest struct {
	Source    string            `json:"source"`
	Kind      string            `json:"kind"`
	Name      string            `json:"name"`
	Overwrite map[string]string `json:"overwrite,omitempty"`
}

type ImportPreview struct {
	Items          []ImportItem        `json:"items"`
	Vars           map[string][]string `json:"vars,omitempty"`
	AgentOverrides []string            `json:"agent_overrides,omitempty"`
}

type ImportItem struct {
	Kind       string   `json:"kind"`
	Name       string   `json:"name"`
	Target     string   `json:"target"`
	Reuse      bool     `json:"reuse"`
	ClashHash  string   `json:"clash_hash,omitempty"`
	Users      []string `json:"users,omitempty"`
	SourceHash string   `json:"source_hash"`
}
