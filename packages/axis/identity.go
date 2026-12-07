package axis

// Identity is the result of server-side transport authentication. Coordinators
// supply it from the authenticated session, never by decoding an action or
// acceptance body. ID and Kind describe the same authenticated principal.
type Identity struct {
	id   string
	kind string
}

// AuthenticatedIdentity is for trusted authentication adapters.
func AuthenticatedIdentity(id, kind string) Identity {
	return Identity{id: id, kind: kind}
}

func (i Identity) valid() bool {
	return i.id != "" && (i.kind == "human" || i.kind == "agent" || i.kind == "service")
}

func (i Identity) human() bool { return i.id != "" && i.kind == "human" }

const (
	SourceWebContent    = "web-content"
	SourceExternalGroup = "external-group"
)
