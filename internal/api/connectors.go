package api

import (
	"net/http"

	configc "github.com/Yud/minimill/internal/contracts/config"
)

// The connectors a project can use: the built-in ones and custom ones from
// folders. A custom
// connector's change is accepted like a workflow's, with POST
// /api/projects/{project}/accept and kind "connector".

// ConnectorList lists a project's connectors, and shares or deletes its
// custom ones.
type ConnectorList interface {
	List(project string) ([]ConnectorInfo, error)
	// Share copies a project's connector to the global folder, accepted.
	Share(project, name string) (ConnectorInfo, error)
	// Delete deletes the custom connector a project shows for a name: its
	// own folder, else the global one.
	Delete(project, name string) error
}

// ConnectorInfo is one connector a project can use.
type ConnectorInfo struct {
	Name string `json:"name"`
	// Origin is builtin, project or global.
	Origin string `json:"origin"`
	// Path is a custom connector's folder.
	Path string `json:"path,omitempty"`
	// AlsoGlobal is set on a project connector that was also shared.
	AlsoGlobal bool `json:"also_global,omitempty"`
	// State is empty when it's accepted as it is; else new, modified or
	// deleted, waiting to be accepted.
	State configc.ChangeState `json:"state,omitempty"`
	// Current and Accepted are content hashes of a custom connector's
	// folder.
	Current  string `json:"current,omitempty"`
	Accepted string `json:"accepted,omitempty"`
	// Unavailable says why it can't run, such as Go not being installed;
	// empty if it can.
	Unavailable string           `json:"unavailable,omitempty"`
	Problems    configc.Problems `json:"problems,omitempty"`
}

func (s *Server) projectConnectors(w http.ResponseWriter, r *http.Request) {
	if s.o.ConnectorList == nil {
		writeError(w, http.StatusNotImplemented, "this Minimill can't list connectors")
		return
	}
	list, err := s.o.ConnectorList.List(r.PathValue("project"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if list == nil {
		list = []ConnectorInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"connectors": list})
}

func (s *Server) shareConnector(w http.ResponseWriter, r *http.Request) {
	if s.o.ConnectorList == nil {
		writeError(w, http.StatusNotImplemented, "this Minimill can't share connectors")
		return
	}
	// An empty JSON object: a command carries JSON (see decode).
	var req struct{}
	if !decode(w, r, &req) {
		return
	}
	c, err := s.o.ConnectorList.Share(r.PathValue("project"), r.PathValue("connector"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) deleteConnector(w http.ResponseWriter, r *http.Request) {
	if s.o.ConnectorList == nil {
		writeError(w, http.StatusNotImplemented, "this Minimill can't delete connectors")
		return
	}
	s.done(w, s.o.ConnectorList.Delete(r.PathValue("project"), r.PathValue("connector")))
}
