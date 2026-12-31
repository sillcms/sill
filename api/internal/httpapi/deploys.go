package httpapi

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/idempotency"
	"gocms/api/internal/logging"
	"gocms/api/internal/settings"
)

func registerDeployHookRoutes(adm fiber.Router, d Deps) {
	adm.Get("/deploy-hooks", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		list, err := d.DeployHooks.List(c.Context())
		if err != nil {
			return err
		}
		for i := range list {
			list[i] = hookFor(c, list[i])
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Patch("/deploy-hooks/:name", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		in, err := bindBody[deploy.HookInput](c)
		if err != nil {
			return err
		}
		hook, err := d.DeployHooks.Update(c.Context(), c.Params("name"), in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, hookFor(c, hook))
	})
	adm.Post("/deploy-hooks/:name/run", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		if err := d.DeployHooks.Run(c.Context(), c.Params("name"), &u.ID); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusAccepted)
	})
}

// hookFor returns hook with its last run as the caller sees it in GET /deploys.
func hookFor(c fiber.Ctx, hook deploy.Hook) deploy.Hook {
	if hook.LastRun != nil {
		u, _ := auth.UserFromContext(c)
		run := runFor(u, *hook.LastRun)
		hook.LastRun = &run
	}
	return hook
}

// mayReadRuns reports whether u may read the publishing history and the live
// state: whoever may publish the site sees what it published.
func mayReadRuns(u *auth.User) bool {
	return u.Has(auth.CapDeploysRun) || u.Has(auth.CapDeploysManage)
}

// runTextCaps open what a run's text can name: an entry, a release, a term, a
// menu, a redirect or a file. The run does not record which one that is, so reading the
// text takes all of them.
var runTextCaps = []auth.Capability{
	auth.CapEntriesRead, auth.CapEntriesEditAny, auth.CapTermsManage, auth.CapMenusManage, auth.CapRedirectsManage,
	auth.CapMediaUpload, auth.CapMediaManageAny,
}

// summaryCaps lists what a caller needs to read r's summary: runTextCaps, plus
// the capability that opens a global, a language or a hook when it names one,
// since editors hold none of those. The wording is matched anywhere because a
// retry quotes the summary it repeats. An entry title with the same wording
// hides its summary too, which shows too little and never too much.
func summaryCaps(r deploy.Run) []auth.Capability {
	caps := slices.Clone(runTextCaps)
	if strings.Contains(r.Summary, " global '") || strings.Contains(r.Summary, " language '") {
		caps = append(caps, auth.CapSettingsManage)
	}
	if r.HookName != "" && r.Summary == deploy.ManualHookSummary(r.HookName) {
		caps = append(caps, auth.CapDeploysManage)
	}
	return caps
}

// failedPageFor returns page when u may read everything it can name, else "".
func failedPageFor(u *auth.User, page string) string {
	if slices.ContainsFunc(runTextCaps, func(c auth.Capability) bool { return !u.Has(c) }) {
		return ""
	}
	return page
}

// runFor returns r with only the names u may open elsewhere in the admin API:
// people as in GET /users, hooks as in GET /deploy-hooks, and the text when u
// may open everything it can name.
func runFor(u *auth.User, r deploy.Run) deploy.Run {
	lacks := func(c auth.Capability) bool { return !u.Has(c) }
	if slices.ContainsFunc(summaryCaps(r), lacks) {
		r.Summary = ""
	}
	r.FailedPage = failedPageFor(u, r.FailedPage)
	if lacks(auth.CapDeploysManage) {
		r.HookName = ""
	}
	if lacks(auth.CapUsersManage) && lacks(auth.CapEntriesRead) {
		r.Actor, r.Impersonator = nil, nil
	}
	return r
}

// entryRuns answers ?entry=<id>&since=<time> for a caller who may open the entry.
func entryRuns(c fiber.Ctx, d Deps, u *auth.User, limit, offset int) ([]deploy.Run, error) {
	id, err := uuid.Parse(c.Query("entry"))
	if err != nil {
		return nil, fiber.NewError(fiber.StatusBadRequest, "entry must be an entry id")
	}
	since, err := time.Parse(time.RFC3339, c.Query("since"))
	if err != nil {
		return nil, fiber.NewError(fiber.StatusBadRequest, "since must be an RFC 3339 time such as 2026-01-31T00:00:00Z")
	}
	if !u.Has(auth.CapEntriesRead) {
		return nil, fiber.NewError(fiber.StatusForbidden, "forbidden")
	}
	e, err := d.Store.GetForEdit(c.Context(), id)
	if err != nil {
		return nil, err
	}
	if !auth.CanAccessEntry(u, e.AuthorID) {
		return nil, fiber.NewError(fiber.StatusForbidden, "forbidden")
	}
	return deploy.ListEntryRuns(c.Context(), d.Pool, id, since, limit, offset)
}

func registerDeployRoutes(adm fiber.Router, d Deps) {
	read := auth.RequireAny(auth.CapDeploysRun, auth.CapDeploysManage)
	adm.Get("/deploys", read, func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		var list []deploy.Run
		if c.Query("entry") == "" && c.Query("since") == "" {
			list, err = deploy.ListRuns(c.Context(), d.Pool, limit, offset)
		} else {
			list, err = entryRuns(c, d, u, limit, offset)
		}
		if err != nil {
			return err
		}
		for i := range list {
			list[i] = runFor(u, list[i])
		}
		return sendData(c, fiber.StatusOK, list)
	})
	// Registered before /deploys/:id, which would otherwise match "live".
	adm.Get("/deploys/live", read, func(c fiber.Ctx) error {
		state, err := deploy.Live(c.Context(), d.Pool)
		if err != nil {
			return err
		}
		if d.CloudflarePagesProject != "" {
			pages, err := deploy.ReadPagesState(d.CloudflarePagesOutputDir, d.CloudflarePagesProject)
			if err != nil {
				return err
			}
			pages.Project = d.CloudflarePagesProject
			// Read here, so it holds from the moment the mode changes, without a deploy run.
			if d.Settings != nil && pages.UploadedAt != nil {
				mode, err := d.Settings.RenderMode(c.Context())
				if err != nil {
					return err
				}
				if mode != settings.RenderStatic {
					pages.Failure = deploy.PagesLeftOnline
				}
			}
			state.CloudflarePages = &pages
		}
		u, _ := auth.UserFromContext(c)
		for _, r := range []*deploy.Run{state.Live, state.LatestFailed} {
			if r != nil {
				*r = runFor(u, *r)
			}
		}
		return sendData(c, fiber.StatusOK, state)
	})
	adm.Get("/deploys/:id", read, func(c fiber.Ctx) error {
		id, err := strconv.ParseInt(c.Params("id"), 10, 64)
		if err != nil {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		run, err := deploy.GetRun(c.Context(), d.Pool, id)
		if errors.Is(err, deploy.ErrRunNotFound) {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		return sendData(c, fiber.StatusOK, runFor(u, run))
	})
	adm.Post("/deploys/:id/retry", auth.Require(auth.CapDeploysManage), retryableRun(d), idempotentCreate(d), func(c fiber.Ctx) error {
		run := fiber.Locals[deploy.Run](c, retryRunKey{})
		if run.Status == "running" {
			return fiber.NewError(fiber.StatusConflict, "deploy run is still running")
		}
		u, _ := auth.UserFromContext(c)
		summary := fmt.Sprintf("Retried run %d (%s)", run.ID, run.Summary)
		var err error
		switch run.Kind {
		case deploy.KindPublish, deploy.KindRepublish:
			err = pgx.BeginFunc(c.Context(), d.Pool, func(tx pgx.Tx) error {
				if err := d.Deploys.RetryTx(c.Context(), tx, run.ID, deploy.Change{Kind: run.Kind, ActorID: &u.ID, Summary: summary}); err != nil {
					return err
				}
				return acceptedTx(c, tx)
			})
		case deploy.KindCacheClear:
			_, err = d.Settings.ClearCache(c.Context(), u.ID, summary)
			if rl, ok := errors.AsType[settings.CacheClearRateLimitError](err); ok {
				return tooManyRequests(c, 1, rl.RetryAfter, rl.Error())
			}
		default:
			return fiber.NewError(fiber.StatusConflict, "this deploy run cannot be retried")
		}
		if err != nil {
			return err
		}
		logging.FromContext(c.Context()).InfoContext(c.Context(), "deploy retried", "event", "deploy.retried", "actor_id", u.ID, "deploy_id", run.ID, "kind", run.Kind)
		return c.SendStatus(fiber.StatusAccepted)
	})
	// deploys:manage includes running a deploy, so tokens scoped to it before
	// deploys:run existed keep working. Editors may publish 10 times a minute,
	// counted per API instance; administrators are not limited.
	perEditor := auth.NewRateLimiter(10, time.Minute)
	adm.Post("/deploys", auth.RequireAny(auth.CapDeploysRun, auth.CapDeploysManage), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		if !u.Has(auth.CapDeploysManage) {
			if ok, retryAfter := perEditor.Allow(u.ID.String()); !ok {
				return tooManyRequests(c, 10, retryAfter, "too many deploys; try again in a minute")
			}
		}
		return c.Next()
	}, idempotentCreate(d), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		err := pgx.BeginFunc(c.Context(), d.Pool, func(tx pgx.Tx) error {
			if err := d.Deploys.TriggerTx(c.Context(), tx, deploy.Change{
				Kind:    deploy.KindRepublish,
				ActorID: &u.ID,
				Summary: "Republished the site",
			}); err != nil {
				return err
			}
			return acceptedTx(c, tx)
		})
		if err != nil {
			return err
		}
		logging.FromContext(c.Context()).InfoContext(c.Context(), "deploy started", "event", "deploy.triggered", "actor_id", u.ID)
		return c.SendStatus(fiber.StatusAccepted)
	})
}

// acceptedTx answers 202 and stores that answer for the request's
// Idempotency-Key in the transaction that queued the run, so a repeated
// request never queues a second one.
func acceptedTx(c fiber.Ctx, tx pgx.Tx) error {
	if err := c.SendStatus(fiber.StatusAccepted); err != nil {
		return err
	}
	return idempotency.CompleteTx(c, tx)
}

type retryRunKey struct{}

// retryableRun loads the run to retry and checks the permission its kind
// needs. It runs before idempotentCreate, which would otherwise replay a
// cache clear accepted for a full token to the same user's token scoped to
// deploys:manage. POST /cache/clear needs settings:manage, so a retried clear
// does too.
func retryableRun(d Deps) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := strconv.ParseInt(c.Params("id"), 10, 64)
		if err != nil {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		run, err := deploy.GetRun(c.Context(), d.Pool, id)
		if errors.Is(err, deploy.ErrRunNotFound) {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		if err != nil {
			return err
		}
		if u, _ := auth.UserFromContext(c); run.Kind == deploy.KindCacheClear && !u.Has(auth.CapSettingsManage) {
			return auth.MissingCapabilityError{Capability: auth.CapSettingsManage}
		}
		fiber.Locals(c, retryRunKey{}, run)
		return c.Next()
	}
}
