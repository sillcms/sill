package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gocms/api/internal/audit"
	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/terms"
)

type emptyInput struct{}

type listEntriesInput struct {
	Type   string `json:"type,omitempty"`
	Lang   string `json:"lang,omitempty"`
	Status string `json:"status,omitempty"`
	Q      string `json:"q,omitempty"`
	Group  string `json:"translation_group,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	Offset int    `json:"offset,omitempty"`
}

type searchEntriesInput struct {
	Query string `json:"query"`
	Lang  string `json:"lang,omitempty"`
	Mode  string `json:"mode,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

type idInput struct {
	ID string `json:"id"`
}

type listTermsInput struct {
	Taxonomy string `json:"taxonomy,omitempty"`
	Lang     string `json:"lang,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Offset   int    `json:"offset,omitempty"`
}

type listMediaInput struct {
	Limit  int `json:"limit,omitempty"`
	Offset int `json:"offset,omitempty"`
}

type entryInput struct {
	Type             string          `json:"type"`
	Slug             string          `json:"slug"`
	Lang             string          `json:"lang"`
	TranslationGroup string          `json:"translation_group,omitempty"`
	Title            string          `json:"title"`
	Body             json.RawMessage `json:"body,omitempty"`
	SEO              json.RawMessage `json:"seo,omitempty"`
	Fields           json.RawMessage `json:"fields,omitempty"`
	PublishAt        *time.Time      `json:"publish_at,omitempty"`
	CommentsClosed   *bool           `json:"comments_closed,omitempty"`
}

type updateEntryInput struct {
	ID              string `json:"id"`
	ExpectedVersion int    `json:"expected_version,omitempty"`
	entryInput
}

type publishDraftInput struct {
	ID              string `json:"id"`
	ExpectedVersion int    `json:"expected_version,omitempty"`
}

type submitReviewInput struct {
	ID         string `json:"id"`
	ReviewerID string `json:"reviewer_id,omitempty"`
	Note       string `json:"note,omitempty"`
}

type setEntryTermsInput struct {
	ID      string      `json:"id"`
	TermIDs []uuid.UUID `json:"term_ids"`
}

type revisionInput struct {
	EntryID    string `json:"entry_id"`
	RevisionID string `json:"revision_id,omitempty"`
}

type toolMetadata struct {
	Name        string               `json:"name"`
	Description string               `json:"description,omitempty"`
	Annotations *mcp.ToolAnnotations `json:"annotations,omitempty"`
}

func registerTools(server *mcp.Server, d Deps) []toolMetadata {
	var tools []toolMetadata
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	additive := &mcp.ToolAnnotations{DestructiveHint: boolPtr(false)}
	destructive := &mcp.ToolAnnotations{DestructiveHint: boolPtr(true)}

	addTool(server, d, &tools, "list_entries", "List entries visible to the caller. Entry bodies, seo objects, excerpts and custom fields count toward 1 MiB in list order. The first entry whose text does not fit, and every entry after it, has body_omitted true instead of body and fields; seo and excerpt stay, and get_entry returns it whole. Does not change the public site.", listEntriesSchema, readOnly,
		func(ctx context.Context, req *mcp.CallToolRequest, in listEntriesInput) ([]content.Entry, error) {
			u, err := requireCapability(req, auth.CapEntriesRead)
			if err != nil {
				return nil, err
			}
			f := content.ListFilter{Type: in.Type, Lang: in.Lang, Status: in.Status, Q: in.Q, Limit: clampLimit(in.Limit), Offset: max(in.Offset, 0), TextBytes: 1 << 20}
			if in.Group != "" {
				group, err := parseUUID(in.Group)
				if err != nil {
					return nil, err
				}
				f.TranslationGroup = &group
			}
			if !u.Has(auth.CapEntriesEditAny) {
				f.AuthorID = &u.ID
			}
			return d.Store.ListAll(ctx, f)
		})

	addTool(server, d, &tools, "search_entries", "Search entries visible to the caller by keyword, best match first. Does not change the public site.", searchEntriesSchema, readOnly,
		func(ctx context.Context, req *mcp.CallToolRequest, in searchEntriesInput) ([]content.EntryHit, error) {
			u, err := requireCapability(req, auth.CapEntriesRead)
			if err != nil {
				return nil, err
			}
			mode, err := content.ParseSearchMode(in.Mode)
			if err != nil {
				return nil, err
			}
			q := content.SearchQuery{Query: in.Query, Lang: in.Lang, Mode: mode, Limit: content.ClampSearchLimit(in.Limit)}
			if !u.Has(auth.CapEntriesEditAny) {
				q.AuthorID = &u.ID
			}
			var searcher content.Searcher = d.Store
			if d.Search != nil {
				searcher = d.Search
			}
			return searcher.SearchEntries(ctx, q)
		})

	addTool(server, d, &tools, "get_entry", "Read one entry visible to the caller. Does not change the public site.", idSchema, readOnly,
		func(ctx context.Context, req *mcp.CallToolRequest, in idInput) (content.Entry, error) {
			u, err := requireCapability(req, auth.CapEntriesRead)
			if err != nil {
				return content.Entry{}, err
			}
			id, err := parseUUID(in.ID)
			if err != nil {
				return content.Entry{}, err
			}
			entry, err := d.Store.GetForEdit(ctx, id)
			if err != nil {
				return content.Entry{}, err
			}
			if !auth.CanAccessEntry(u, entry.AuthorID) {
				return content.Entry{}, errForbidden
			}
			return entry, nil
		})

	addTool(server, d, &tools, "list_terms", "List the terms of the site's taxonomies: categories, tags and any other the site declares. Does not change the public site.", listTermsSchema(d.taxonomyKeys()), readOnly,
		func(ctx context.Context, req *mcp.CallToolRequest, in listTermsInput) ([]terms.Term, error) {
			if _, err := requireCapability(req, auth.CapTermsManage); err != nil {
				return nil, err
			}
			return d.Terms.List(ctx, in.Taxonomy, in.Lang, clampLimit(in.Limit), in.Offset)
		})

	addTool(server, d, &tools, "list_menus", "List navigation menus. Does not change the public site.", emptySchema, readOnly,
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyInput) ([]menus.Menu, error) {
			if _, err := requireCapability(req, auth.CapMenusManage); err != nil {
				return nil, err
			}
			return d.Menus.List(ctx)
		})

	addTool(server, d, &tools, "get_menu", "Read one navigation menu. Does not change the public site.", idSchema, readOnly,
		func(ctx context.Context, req *mcp.CallToolRequest, in idInput) (menus.Menu, error) {
			if _, err := requireCapability(req, auth.CapMenusManage); err != nil {
				return menus.Menu{}, err
			}
			id, err := parseUUID(in.ID)
			if err != nil {
				return menus.Menu{}, err
			}
			return d.Menus.Get(ctx, id)
		})

	addTool(server, d, &tools, "list_redirects", "List managed redirects. Does not change the public site.", emptySchema, readOnly,
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyInput) ([]redirects.Redirect, error) {
			if _, err := requireCapability(req, auth.CapRedirectsManage); err != nil {
				return nil, err
			}
			return d.Redirects.List(ctx)
		})

	addTool(server, d, &tools, "list_media", "List uploaded media. Does not change the public site.", listMediaSchema, readOnly,
		func(ctx context.Context, req *mcp.CallToolRequest, in listMediaInput) ([]media.Item, error) {
			if _, err := requireCapability(req, auth.CapMediaUpload); err != nil {
				return nil, err
			}
			return d.Media.List(ctx, clampLimit(in.Limit), in.Offset)
		})

	addTool(server, d, &tools, "list_revisions", "List revision metadata for one visible entry. Does not change the public site.", revisionListSchema, readOnly,
		func(ctx context.Context, req *mcp.CallToolRequest, in revisionInput) ([]content.Revision, error) {
			u, err := requireCapability(req, auth.CapEntriesRead)
			if err != nil {
				return nil, err
			}
			entry, err := revisionEntry(ctx, d, in.EntryID)
			if err != nil {
				return nil, err
			}
			if !auth.CanAccessEntry(u, entry.AuthorID) {
				return nil, errForbidden
			}
			return d.Store.ListRevisions(ctx, entry.ID)
		})

	addTool(server, d, &tools, "create_entry", "Create a draft entry. The public site changes only after the entry is published.", entrySchema, additive,
		func(ctx context.Context, req *mcp.CallToolRequest, in entryInput) (content.Entry, error) {
			u, err := requireCapability(req, auth.CapEntriesCreate)
			if err != nil {
				return content.Entry{}, err
			}
			input, err := in.contentInput()
			if err != nil {
				return content.Entry{}, err
			}
			return d.Store.Create(ctx, input, u)
		})

	addTool(server, d, &tools, "update_entry", "Replace an entry's fields. If the entry is published, the change goes to its working draft and the public site is unchanged until publish_entry_draft. Pass expected_version (the version you read) to refuse the save if someone changed the entry since.", updateEntrySchema, destructive,
		func(ctx context.Context, req *mcp.CallToolRequest, in updateEntryInput) (content.Entry, error) {
			u, err := requireCapability(req, auth.CapEntriesEditOwn)
			if err != nil {
				return content.Entry{}, err
			}
			id, err := parseUUID(in.ID)
			if err != nil {
				return content.Entry{}, err
			}
			input, err := in.contentInput()
			if err != nil {
				return content.Entry{}, err
			}
			return d.Store.Save(ctx, id, input, u, content.SaveOptions{IfVersion: in.ExpectedVersion})
		})

	addTool(server, d, &tools, "publish_entry_draft", "Make a published entry's working draft live, purging affected pages. Pass expected_version to refuse if the entry changed since you read it."+pendingReviewNote, publishDraftSchema, destructive,
		func(ctx context.Context, req *mcp.CallToolRequest, in publishDraftInput) (content.Entry, error) {
			u, err := requireCapability(req, auth.CapEntriesPublishOwn)
			if err != nil {
				return content.Entry{}, err
			}
			id, err := parseUUID(in.ID)
			if err != nil {
				return content.Entry{}, err
			}
			current, err := d.Store.Get(ctx, id)
			if err != nil {
				return content.Entry{}, err
			}
			if !auth.CanPublishEntry(u, current.AuthorID) {
				return content.Entry{}, errForbidden
			}
			version := in.ExpectedVersion
			if version == 0 {
				version = current.Version
			}
			return publishOrSubmit(ctx, d, id, u, func() (content.Entry, error) {
				return d.Store.PublishDraft(ctx, id, version, u)
			})
		})

	addTool(server, d, &tools, "submit_entry_for_review", "Send an entry, or a published entry's working draft, for editorial review, optionally naming the reviewer. Does not change the public site.", submitReviewSchema, additive,
		func(ctx context.Context, req *mcp.CallToolRequest, in submitReviewInput) (content.Review, error) {
			u, err := requireCapability(req, auth.CapEntriesEditOwn)
			if err != nil {
				return content.Review{}, err
			}
			id, err := parseUUID(in.ID)
			if err != nil {
				return content.Review{}, err
			}
			review := content.ReviewInput{Note: in.Note}
			if in.ReviewerID != "" {
				reviewer, err := parseUUID(in.ReviewerID)
				if err != nil {
					return content.Review{}, err
				}
				review.ReviewerID = &reviewer
			}
			return d.Store.SubmitForReview(ctx, id, review, u)
		})

	addTool(server, d, &tools, "publish_entry", "Publish an entry now, making it visible on the public site and purging affected pages."+pendingReviewNote, idSchema, destructive,
		func(ctx context.Context, req *mcp.CallToolRequest, in idInput) (content.Entry, error) {
			return setEntryStatus(ctx, req, d, in.ID, "published")
		})

	addTool(server, d, &tools, "unpublish_entry", "Return a published entry to draft, removing it from the public site and purging affected pages.", idSchema, destructive,
		func(ctx context.Context, req *mcp.CallToolRequest, in idInput) (content.Entry, error) {
			return setEntryStatus(ctx, req, d, in.ID, "draft")
		})

	addTool(server, d, &tools, "set_entry_terms", "Replace an entry's categories, tags and other terms. A term's taxonomy must cover the entry's type. Published entries change their public term archives after the publish purge; while the site requires approval, a published entry's change waits in its working draft until the draft is published.", setEntryTermsSchema, destructive,
		func(ctx context.Context, req *mcp.CallToolRequest, in setEntryTermsInput) ([]terms.Term, error) {
			u, err := requireCapability(req, auth.CapEntriesEditOwn)
			if err != nil {
				return nil, err
			}
			id, err := parseUUID(in.ID)
			if err != nil {
				return nil, err
			}
			if in.TermIDs == nil {
				return nil, safeError("term_ids is required")
			}
			if err := d.Terms.SetEntryTermsBy(ctx, id, in.TermIDs, "", u); err != nil {
				return nil, err
			}
			return d.Terms.EntryTerms(ctx, id)
		})

	addTool(server, d, &tools, "create_redirect", "Create a redirect rule. The public front door uses it after the publish purge.", redirectSchema, additive,
		func(ctx context.Context, req *mcp.CallToolRequest, in redirects.Input) (redirects.Redirect, error) {
			u, err := requireCapability(req, auth.CapRedirectsManage)
			if err != nil {
				return redirects.Redirect{}, err
			}
			saved, err := d.Redirects.Create(ctx, in, &u.ID)
			if err != nil {
				return redirects.Redirect{}, err
			}
			return saved.Redirect, nil
		})

	addTool(server, d, &tools, "restore_revision", "Restore one revision into its entry. If the entry is published, it goes to the working draft and the public site is unchanged until publish_entry_draft.", restoreRevisionSchema, destructive,
		func(ctx context.Context, req *mcp.CallToolRequest, in revisionInput) (content.Entry, error) {
			u, err := requireCapability(req, auth.CapEntriesEditOwn)
			if err != nil {
				return content.Entry{}, err
			}
			entry, err := revisionEntry(ctx, d, in.EntryID)
			if err != nil {
				return content.Entry{}, err
			}
			if !auth.CanAccessEntry(u, entry.AuthorID) {
				return content.Entry{}, errForbidden
			}
			revisionID, err := parseRevisionUUID(in.RevisionID)
			if err != nil {
				return content.Entry{}, err
			}
			return d.Store.RestoreRevision(ctx, entry.ID, revisionID, u)
		})

	addTool(server, d, &tools, "delete_entry", "Delete an entry, removing it and its public pages from the site after the publish purge.", idSchema, destructive,
		func(ctx context.Context, req *mcp.CallToolRequest, in idInput) (deletedOutput, error) {
			u, err := requireCapability(req, auth.CapEntriesDeleteOwn)
			if err != nil {
				return deletedOutput{}, err
			}
			id, err := parseUUID(in.ID)
			if err != nil {
				return deletedOutput{}, err
			}
			current, err := d.Store.Get(ctx, id)
			if err != nil {
				return deletedOutput{}, err
			}
			if !auth.CanDeleteEntry(u, current.AuthorID, current.Status) {
				return deletedOutput{}, errForbidden
			}
			deleted, err := d.Store.Delete(ctx, id, u)
			if err != nil {
				return deletedOutput{}, err
			}
			return deletedOutput{Deleted: true, objectID: id.String(), objectName: deleted.Title}, nil
		})

	addTool(server, d, &tools, "delete_redirect", "Delete a redirect rule, removing it from the public front door after the publish purge.", idSchema, destructive,
		func(ctx context.Context, req *mcp.CallToolRequest, in idInput) (deletedOutput, error) {
			if _, err := requireCapability(req, auth.CapRedirectsManage); err != nil {
				return deletedOutput{}, err
			}
			id, err := parseUUID(in.ID)
			if err != nil {
				return deletedOutput{}, err
			}
			deleted, err := d.Redirects.Delete(ctx, id)
			if err != nil {
				return deletedOutput{}, err
			}
			return deletedOutput{Deleted: true, objectID: deleted.ID.String(), objectName: deleted.SourcePath}, nil
		})
	return tools
}

type mcpAuditAction struct {
	action        string
	kind          string
	coalesceDraft bool
}

var mcpAuditActions = map[string]mcpAuditAction{
	"create_entry":            {action: "entries.create", kind: "entry"},
	"update_entry":            {action: "entries.save", kind: "entry", coalesceDraft: true},
	"publish_entry_draft":     {action: "entries.publish", kind: "entry"},
	"submit_entry_for_review": {action: "entries.review", kind: "entry"},
	"publish_entry":           {action: "entries.publish", kind: "entry"},
	"unpublish_entry":         {action: "entries.unpublish", kind: "entry"},
	"set_entry_terms":         {action: "entries.terms", kind: "entry"},
	"create_redirect":         {action: "redirects.create", kind: "redirect"},
	"restore_revision":        {action: "entries.restore", kind: "entry"},
	"delete_entry":            {action: "entries.delete", kind: "entry"},
	"delete_redirect":         {action: "redirects.delete", kind: "redirect"},
}

// auditWrite records one successful MCP write. As in the admin middleware the
// insert outlives the tool call only for its own short timeout and its failure
// never changes the answer.
func auditWrite(ctx context.Context, store *audit.Store, u *auth.User, tool string, in, out any) {
	if store == nil {
		return
	}
	a, ok := mcpAuditActions[tool]
	if !ok {
		return
	}
	objectID, objectName := mcpObject(in, out)
	action := a.action
	entry, _ := out.(content.Entry)
	if action == "entries.publish" && entry.Status == "pending_review" {
		action = "entries.review"
	}
	tokenID := u.APITokenID
	if tokenID == nil {
		tokenID = u.OAuthFamilyID
	}
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := store.Record(recordCtx, audit.Input{
		UserID:        u.ID,
		TokenID:       tokenID,
		TokenName:     u.Agent,
		Via:           audit.ViaMCP,
		Action:        action,
		ObjectKind:    a.kind,
		ObjectID:      objectID,
		ObjectName:    objectName,
		CoalesceDraft: a.coalesceDraft,
		DraftID:       entry.DraftID,
	}); err != nil {
		slog.ErrorContext(recordCtx, "audit record failed", "event", "audit.record_failed", "err", err)
	}
}

func mcpObject(in, out any) (string, string) {
	var id string
	switch v := in.(type) {
	case updateEntryInput:
		id = v.ID
	case publishDraftInput:
		id = v.ID
	case submitReviewInput:
		id = v.ID
	case idInput:
		id = v.ID
	case setEntryTermsInput:
		id = v.ID
	case revisionInput:
		id = v.EntryID
	}
	switch v := out.(type) {
	case content.Entry:
		return v.ID.String(), v.Title
	case redirects.Redirect:
		return v.ID.String(), v.SourcePath
	case content.Review:
		return v.EntryID.String(), ""
	case deletedOutput:
		return v.objectID, v.objectName
	}
	return id, ""
}

func addTool[In, Out any](server *mcp.Server, d Deps, tools *[]toolMetadata, name, description string, inputSchema any, annotations *mcp.ToolAnnotations, handler func(context.Context, *mcp.CallToolRequest, In) (Out, error)) {
	*tools = append(*tools, toolMetadata{Name: name, Description: description, Annotations: annotations})
	// With no Content set, the SDK validates the output against OutputSchema and
	// sends it as both structuredContent and a JSON text block.
	mcp.AddTool(server, &mcp.Tool{
		Name:         name,
		Description:  description,
		InputSchema:  inputSchema,
		OutputSchema: outputSchemaFor[Out](name),
		Annotations:  annotations,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, toolOutput[Out], error) {
		if annotations == nil || !annotations.ReadOnlyHint {
			u, err := userFromRequest(req)
			if err != nil {
				return nil, toolOutput[Out]{}, safeToolError(ctx, name, errUnauthenticated)
			}
			if u.ReadOnly {
				return nil, toolOutput[Out]{}, safeToolError(ctx, name, errForbidden)
			}
			if d.Writes != nil {
				if allowed, _ := d.Writes.Allow(u.ID.String()); !allowed {
					return nil, toolOutput[Out]{}, safeToolError(ctx, name, errTooManyWrites)
				}
			}
			// /mcp sits outside the admin group that credits the signed-in
			// user, so a write names the token's user here.
			ctx = deploy.WithActor(ctx, u.ID)
		}
		out, err := handler(ctx, req, in)
		if err != nil {
			return nil, toolOutput[Out]{}, safeToolError(ctx, name, err)
		}
		if annotations == nil || !annotations.ReadOnlyHint {
			if u, err := userFromRequest(req); err == nil {
				auditWrite(ctx, d.Audit, u, name, in, out)
			}
		}
		withoutAdminFields(&out)
		if e, ok := any(&out).(*content.Entry); ok {
			u, _ := userFromRequest(req)
			*e = e.ForReader(u)
		}
		return nil, toolOutput[Out]{Data: out}, nil
	})
}

func setEntryStatus(ctx context.Context, req *mcp.CallToolRequest, d Deps, rawID, status string) (content.Entry, error) {
	u, err := requireCapability(req, auth.CapEntriesPublishOwn)
	if err != nil {
		return content.Entry{}, err
	}
	id, err := parseUUID(rawID)
	if err != nil {
		return content.Entry{}, err
	}
	if status != "published" {
		return d.Store.SetStatusAs(ctx, id, status, nil, u)
	}
	return publishOrSubmit(ctx, d, id, u, func() (content.Entry, error) {
		return d.Store.SetStatusAs(ctx, id, status, nil, u)
	})
}

const pendingReviewNote = " When the site requires approval and the entry has none of its current version, it is sent for review instead and the result's status is pending_review."

// publishOrSubmit runs publish. When the site requires an approval the entry
// lacks, it sends the entry for review instead, unless a round is already in
// review, and returns it with status pending_review, so an agent's change
// never goes live on its own.
func publishOrSubmit(ctx context.Context, d Deps, id uuid.UUID, u *auth.User, publish func() (content.Entry, error)) (content.Entry, error) {
	e, err := publish()
	if !errors.Is(err, content.ErrApprovalRequired) {
		return e, err
	}
	inReview, err := d.Store.IsReviewInProgress(ctx, id)
	if err != nil {
		return content.Entry{}, err
	}
	if !inReview {
		if _, err := d.Store.SubmitForReview(ctx, id, content.ReviewInput{}, u); err != nil {
			return content.Entry{}, err
		}
	}
	if e, err = d.Store.Get(ctx, id); err != nil {
		return content.Entry{}, err
	}
	e.Status = "pending_review"
	return e, nil
}

func revisionEntry(ctx context.Context, d Deps, rawID string) (content.Entry, error) {
	id, err := parseUUID(rawID)
	if err != nil {
		return content.Entry{}, err
	}
	return d.Store.Get(ctx, id)
}

func (in entryInput) contentInput() (content.Input, error) {
	out := content.Input{
		Type:           in.Type,
		Slug:           in.Slug,
		Lang:           in.Lang,
		Title:          in.Title,
		Body:           in.Body,
		SEO:            in.SEO,
		Fields:         in.Fields,
		PublishAt:      in.PublishAt,
		CommentsClosed: in.CommentsClosed,
	}
	if in.TranslationGroup != "" {
		group, err := parseUUID(in.TranslationGroup)
		if err != nil {
			return out, err
		}
		out.TranslationGroup = &group
	}
	return out, nil
}

func boolPtr(v bool) *bool { return &v }

func clampLimit(limit int) int {
	if limit <= 0 {
		return 50
	}
	if limit > 100 {
		return 100
	}
	return limit
}

func schema(properties map[string]any, required ...string) map[string]any {
	return map[string]any{
		"type":                 "object",
		"properties":           properties,
		"required":             required,
		"additionalProperties": false,
	}
}

func stringSchema(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func idStringSchema(description string) map[string]any {
	return map[string]any{"type": "string", "format": "uuid", "description": description}
}

var emptySchema = schema(map[string]any{})

var idSchema = schema(map[string]any{
	"id": idStringSchema("entry, menu or redirect id"),
}, "id")

var listEntriesSchema = schema(map[string]any{
	"type":              stringSchema("optional entry type filter, such as post or page"),
	"lang":              stringSchema("optional language filter"),
	"status":            map[string]any{"type": "string", "enum": []string{"draft", "scheduled", "published", "private", "trash"}, "description": "optional status filter"},
	"q":                 stringSchema("optional case-insensitive text matched against title and slug"),
	"translation_group": stringSchema("optional translation group id: lists the entry and its translations"),
	"limit":             map[string]any{"type": "integer", "description": "maximum entries to return; clamped to 100, default 50"},
	"offset":            map[string]any{"type": "integer", "description": "entries to skip; default 0"},
})

var searchEntriesSchema = schema(map[string]any{
	"query": stringSchema("words to find in titles and bodies; quoted phrases, OR and -word work as in web search"),
	"lang":  stringSchema("optional language filter"),
	"mode":  map[string]any{"type": "string", "enum": []string{string(content.SearchKeyword)}, "description": "search mode; only keyword for now, the default"},
	"limit": map[string]any{"type": "integer", "description": "maximum results to return; clamped to 100, default 20"},
}, "query")

func listTermsSchema(taxonomies []string) map[string]any {
	return schema(map[string]any{
		"taxonomy": map[string]any{"type": "string", "enum": taxonomies, "description": "optional taxonomy filter"},
		"lang":     stringSchema("optional language filter"),
		"limit":    map[string]any{"type": "integer", "minimum": 1, "description": "maximum terms to return; values over 100 return 100, default 50"},
		"offset":   map[string]any{"type": "integer", "minimum": 0, "description": "number of terms to skip"},
	})
}

var listMediaSchema = schema(map[string]any{
	"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "maximum media items to return, 1 to 100, default 50"},
	"offset": map[string]any{"type": "integer", "minimum": 0, "description": "number of media items to skip"},
})

var entrySchema = schema(map[string]any{
	"type":              stringSchema("a content type the site declares, such as post or page"),
	"slug":              stringSchema("lowercase URL slug"),
	"lang":              stringSchema("language code"),
	"translation_group": idStringSchema("optional existing translation group"),
	"title":             stringSchema("entry title"),
	"body":              map[string]any{"type": "array", "description": "Portable Text blocks"},
	"seo":               map[string]any{"type": "object", "description": "SEO metadata"},
	"fields":            map[string]any{"type": "object", "description": "custom field values by field key; one left out keeps its value, null clears it"},
	"publish_at":        map[string]any{"type": "string", "format": "date-time", "description": "optional scheduled publish time"},
	"comments_closed":   map[string]any{"type": "boolean", "description": "optional: true closes comments on this entry"},
}, "type", "slug", "lang", "title")

var updateEntrySchema = schema(map[string]any{
	"id":                idStringSchema("entry id"),
	"type":              stringSchema("a content type the site declares, such as post or page"),
	"slug":              stringSchema("lowercase URL slug"),
	"lang":              stringSchema("language code"),
	"translation_group": idStringSchema("optional existing translation group"),
	"title":             stringSchema("entry title"),
	"body":              map[string]any{"type": "array", "description": "Portable Text blocks"},
	"seo":               map[string]any{"type": "object", "description": "SEO metadata"},
	"fields":            map[string]any{"type": "object", "description": "custom field values by field key; one left out keeps its value, null clears it"},
	"publish_at":        map[string]any{"type": "string", "format": "date-time", "description": "optional scheduled publish time"},
	"comments_closed":   map[string]any{"type": "boolean", "description": "optional: true closes comments on this entry"},
	"expected_version":  map[string]any{"type": "integer", "minimum": 1, "description": "optional version read from get_entry; a stale one fails"},
}, "id", "type", "slug", "lang", "title")

var publishDraftSchema = schema(map[string]any{
	"id":               idStringSchema("entry id"),
	"expected_version": map[string]any{"type": "integer", "minimum": 1, "description": "optional version read from get_entry; a stale one fails"},
}, "id")

var submitReviewSchema = schema(map[string]any{
	"id":          idStringSchema("entry id"),
	"reviewer_id": idStringSchema("optional user id of the reviewer; they must be able to edit the entry"),
	"note":        stringSchema("optional note for the reviewer"),
}, "id")

var setEntryTermsSchema = schema(map[string]any{
	"id":       idStringSchema("entry id"),
	"term_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string", "format": "uuid"}, "description": "complete replacement term id set"},
}, "id", "term_ids")

var redirectSchema = schema(map[string]any{
	"source_path": stringSchema("site path beginning with /, optionally ending in /* for a pattern"),
	"target":      stringSchema("site path or absolute http(s) URL; a pattern target may use :splat in its path"),
	"status":      map[string]any{"type": "integer", "enum": []int{301, 302, 307, 410, 451}},
}, "source_path", "target", "status")

var revisionListSchema = schema(map[string]any{
	"entry_id": idStringSchema("entry id"),
}, "entry_id")

var restoreRevisionSchema = schema(map[string]any{
	"entry_id":    idStringSchema("entry id"),
	"revision_id": idStringSchema("revision id"),
}, "entry_id", "revision_id")

// withoutAdminFields clears what the store's admin reads set on entries and
// only the admin shows: the focus keyword, and the review state and note, since
// MCP tools report review rounds only through submit_entry_for_review.
func withoutAdminFields(out any) {
	switch v := out.(type) {
	case *content.Entry:
		v.ReviewState, v.ReviewNote, v.FocusKeyword = "", "", ""
	case *[]content.Entry:
		for i := range *v {
			(*v)[i].ReviewState, (*v)[i].ReviewNote, (*v)[i].FocusKeyword = "", "", ""
		}
	}
}
