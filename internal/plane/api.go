package plane

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"
)

// Ref is a UUID that the API sends either as a string or as an object with an
// id (the single-item endpoint expands some fields).
type Ref string

// UnmarshalJSON accepts both forms.
func (r *Ref) UnmarshalJSON(data []byte) error {
	var s *string
	if err := json.Unmarshal(data, &s); err == nil {
		if s != nil {
			*r = Ref(*s)
		}
		return nil
	}
	var o struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &o); err != nil {
		return err
	}
	*r = Ref(o.ID)
	return nil
}

// Project is a project.
type Project struct {
	ID         string `json:"id"`
	Identifier string `json:"identifier"`
	Name       string `json:"name"`
}

// WorkItem holds the fields of a work item that are synced.
type WorkItem struct {
	ID              string  `json:"id"`
	SequenceID      int     `json:"sequence_id"`
	Name            string  `json:"name"`
	State           Ref     `json:"state"`
	Priority        string  `json:"priority"`
	Labels          []Ref   `json:"labels"`
	Assignees       []Ref   `json:"assignees"`
	Parent          Ref     `json:"parent"`
	StartDate       string  `json:"start_date"`
	TargetDate      string  `json:"target_date"`
	DescriptionHTML string  `json:"description_html"`
	CreatedAt       string  `json:"created_at"`
	UpdatedAt       string  `json:"updated_at"`
	LastActivityAt  string  `json:"last_activity_at"`
	ArchivedAt      *string `json:"archived_at"`
}

// Stamp is the work item's change stamp.
func (w *WorkItem) Stamp() string {
	if w.LastActivityAt != "" {
		return w.LastActivityAt
	}
	return w.UpdatedAt
}

// Named is a state, label or module.
type Named struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Member is a project member.
type Member struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

// Comment is a work item comment.
type Comment struct {
	ID        string `json:"id"`
	HTML      string `json:"comment_html"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	Actor     Ref    `json:"actor"`
	CreatedBy Ref    `json:"created_by"`
}

// Projects lists the workspace's projects.
func (c *Client) Projects(ctx context.Context) ([]Project, error) {
	return list[Project](ctx, c, "projects/", nil)
}

func pp(project, rest string) string { return "projects/" + project + "/" + rest }

func itemPath(project, id, rest string) string { return pp(project, "work-items/"+id+"/"+rest) }

// Stamps lists every work item's id, number and change stamp.
func (c *Client) Stamps(ctx context.Context, project string) ([]WorkItem, error) {
	return list[WorkItem](ctx, c, pp(project, "work-items/"),
		url.Values{"fields": {"id,sequence_id,last_activity_at,updated_at,archived_at"}})
}

// WorkItems lists every work item with all fields.
func (c *Client) WorkItems(ctx context.Context, project string) ([]WorkItem, error) {
	return list[WorkItem](ctx, c, pp(project, "work-items/"), nil)
}

// WorkItem reads one work item.
func (c *Client) WorkItem(ctx context.Context, project, id string) (*WorkItem, error) {
	var w WorkItem
	_, err := c.do(ctx, http.MethodGet, itemPath(project, id, ""), nil, &w)
	return &w, err
}

// WorkItemByIdentifier resolves an identifier from any project.
func (c *Client) WorkItemByIdentifier(ctx context.Context, identifier string) (*WorkItem, error) {
	var w WorkItem
	_, err := c.do(ctx, http.MethodGet, "work-items/"+url.PathEscape(identifier)+"/", nil, &w)
	return &w, err
}

// States lists the project's states.
func (c *Client) States(ctx context.Context, project string) ([]Named, error) {
	return list[Named](ctx, c, pp(project, "states/"), nil)
}

// Labels lists the project's labels.
func (c *Client) Labels(ctx context.Context, project string) ([]Named, error) {
	return list[Named](ctx, c, pp(project, "labels/"), nil)
}

// Modules lists the project's modules.
func (c *Client) Modules(ctx context.Context, project string) ([]Named, error) {
	return list[Named](ctx, c, pp(project, "modules/"), nil)
}

// Members lists the project's members.
func (c *Client) Members(ctx context.Context, project string) ([]Member, error) {
	return list[Member](ctx, c, pp(project, "members/"), nil)
}

// ModuleItems lists the work items in a module.
func (c *Client) ModuleItems(ctx context.Context, project, module string) ([]WorkItem, error) {
	return list[WorkItem](ctx, c, pp(project, "modules/"+module+"/module-issues/"), nil)
}

// Comments lists a work item's comments.
func (c *Client) Comments(ctx context.Context, project, id string) ([]Comment, error) {
	return list[Comment](ctx, c, itemPath(project, id, "comments/"), nil)
}

// Relations returns the related work item UUIDs, grouped by relation type.
func (c *Client) Relations(ctx context.Context, project, id string) (map[string][]Ref, error) {
	var out map[string][]Ref
	_, err := c.do(ctx, http.MethodGet, itemPath(project, id, "relations/"), nil, &out)
	return out, err
}

// Call is one write to the server, described before it is made.
type Call struct {
	Method string
	Path   string // relative to the workspace
	Body   map[string]any
}

// CreateItemCall creates a work item.
func CreateItemCall(project string, body map[string]any) Call {
	return Call{http.MethodPost, pp(project, "work-items/"), body}
}

// UpdateItemCall changes fields of a work item.
func UpdateItemCall(project, id string, body map[string]any) Call {
	return Call{http.MethodPatch, itemPath(project, id, ""), body}
}

// AddModuleCall puts a work item in a module.
func AddModuleCall(project, module, id string) Call {
	return Call{http.MethodPost, pp(project, "modules/"+module+"/module-issues/"), map[string]any{"issues": []string{id}}}
}

// RemoveModuleCall takes a work item out of a module.
func RemoveModuleCall(project, module, id string) Call {
	return Call{http.MethodDelete, pp(project, "modules/"+module+"/module-issues/"+id+"/"), nil}
}

// AddRelationCall relates two work items.
func AddRelationCall(project, id, relationType, other string) Call {
	return Call{http.MethodPost, itemPath(project, id, "relations/"),
		map[string]any{"relation_type": relationType, "issues": []string{other}}}
}

// RemoveRelationCall removes the relation between two work items.
func RemoveRelationCall(project, id, other string) Call {
	return Call{http.MethodPost, itemPath(project, id, "relations/remove/"), map[string]any{"related_issue": other}}
}

// AddCommentCall adds a comment.
func AddCommentCall(project, id, html string) Call {
	return Call{http.MethodPost, itemPath(project, id, "comments/"), map[string]any{"comment_html": html}}
}

// UpdateCommentCall edits a comment.
func UpdateCommentCall(project, id, comment, html string) Call {
	return Call{http.MethodPatch, itemPath(project, id, "comments/"+comment+"/"), map[string]any{"comment_html": html}}
}

// Send makes a write. It decodes the response into out (if not nil and the
// response has a body) and returns the server time of the write: the later
// of the response's Date header and its own timestamps.
func (c *Client) Send(ctx context.Context, call Call, out any) (time.Time, error) {
	var raw json.RawMessage
	var target any = &optional{&raw}
	var body any
	if call.Body != nil {
		body = call.Body
	}
	when, err := c.do(ctx, call.Method, call.Path, body, target)
	if err != nil {
		return when, err
	}
	var stamps struct {
		CreatedAt string `json:"created_at"`
		UpdatedAt string `json:"updated_at"`
	}
	if json.Unmarshal(raw, &stamps) == nil {
		for _, s := range []string{stamps.CreatedAt, stamps.UpdatedAt} {
			if t, err := time.Parse(time.RFC3339Nano, s); err == nil && t.After(when) {
				when = t.UTC()
			}
		}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return when, err
		}
	}
	return when, nil
}

// optional keeps a response body that may be empty or not JSON (204, ...).
type optional struct{ raw *json.RawMessage }

// UnmarshalJSON stores the bytes.
func (o *optional) UnmarshalJSON(b []byte) error {
	*o.raw = append((*o.raw)[:0], b...)
	return nil
}
