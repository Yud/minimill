package config

// ImportRequest names a built-in or an accepted project definition.
// An empty Name lists available definitions in preview mode.
// Targets maps kind:name to an explicit destination name.
// Overwrite maps kind:name to the destination token shown in the preview.
// ProjectNames names what has no target after the destination project:
// implementer, imported into citadel, becomes implementer-citadel. A
// dependency the project already has, unchanged, is used as it is.
// SourceHashes maps every previewed kind:name to its source hash for apply.
type ImportRequest struct {
	Source       string            `json:"source"`
	Kind         string            `json:"kind"`
	Name         string            `json:"name"`
	Targets      map[string]string `json:"targets,omitempty"`
	Overwrite    map[string]string `json:"overwrite,omitempty"`
	ProjectNames bool              `json:"project_names,omitempty"`
	SourceHashes map[string]string `json:"source_hashes,omitempty"`
}

type ImportAgent struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Model       string   `json:"model,omitempty"`
	Problems    Problems `json:"problems,omitempty"`
}

type ImportPreview struct {
	Agents         []ImportAgent       `json:"agents,omitempty"`
	Workflows      []WorkflowInfo      `json:"workflows,omitempty"`
	Problems       Problems            `json:"problems,omitempty"`
	Names          []string            `json:"names,omitempty"`
	Files          []WorkflowFile      `json:"files,omitempty"`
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
