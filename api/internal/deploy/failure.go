package deploy

import (
	"errors"
	"strings"
	"unicode"
)

// The failure reasons an API response may show. Each is a fixed sentence
// chosen by failure class; no text from build output or an error message goes
// into one, because scrubbing free text of paths, hosts and environment values
// never proved complete. The server log gets the failure cause; raw build
// output is discarded.
const (
	ReasonNetlifyKeyRefused    = "Netlify refused the API key."
	ReasonNetlifySiteMissing   = "The Netlify site does not exist."
	ReasonNetlifyLocked        = "Publishing is locked at Netlify; the ready deploy is not the published deploy."
	ReasonNetlifyGitOnly       = "The Netlify site prevents production deploys through the API."
	ReasonNetlifyRateLimited   = "Netlify allows no more deploys for now; Sill will try again later."
	ReasonNetlifyTimedOut      = "The Netlify upload timed out."
	ReasonNetlifyFailed        = "The Netlify upload failed."
	ReasonBuildFailed          = "The site build failed."
	ReasonBuildTimedOut        = "The site build took longer than the build timeout."
	ReasonHookFailed           = "The deploy hook failed."
	ReasonHookDisabled         = "The deploy hook was turned off before it ran."
	ReasonCDNFailed            = "The CDN purge failed."
	ReasonPagesTooLarge        = "The site is too large for Cloudflare Pages."
	ReasonPagesNotSignedIn     = "The Cloudflare Pages upload is not signed in."
	ReasonPagesTokenRefused    = "Cloudflare refused the API token; check the token, its Cloudflare Pages permission and the account ID."
	ReasonPagesProjectMissing  = "The Cloudflare Pages project does not exist; create it with `wrangler pages project create`, then connect it again if it was connected in the admin."
	ReasonPagesProjectReplaced = "The Cloudflare Pages project was replaced and has to be connected again."
	ReasonPagesTimedOut        = "The Cloudflare Pages upload took longer than the upload timeout."
	ReasonPagesFailed          = "The Cloudflare Pages upload failed; the server log has the details."
	ReasonOther                = "The deploy failed; the server log has the details."

	// ReasonPagesConnectionChanged is the outcome of a publish by hand that found
	// another connection, or none, in place of the one it was queued for.
	ReasonPagesConnectionChanged = "The publishing connection was changed or removed after this publish was queued, so nothing was uploaded; check the connection, then publish again."
)

// BuildError is a static build that ran and failed. Page is the page path the
// build was rendering, or empty when the build report named none that passes
// safePagePath.
type BuildError struct {
	TimedOut bool
	Page     string
	err      error
}

func (e *BuildError) Error() string { return e.err.Error() }

func (e *BuildError) Unwrap() error { return e.err }

// publisherError tags a publisher's error with the reason its class shows.
type publisherError struct {
	reason string
	err    error
}

func (e *publisherError) Error() string { return e.err.Error() }

func (e *publisherError) Unwrap() error { return e.err }

// withReason tags a non-nil err with reason.
func withReason(reason string, err error) error {
	if err == nil {
		return nil
	}
	return &publisherError{reason: reason, err: err}
}

// failureOf returns the reason and failed page to record for a failed run.
// A failed static build takes precedence over other publishers' failures.
func failureOf(err error) (reason, page string) {
	var be *BuildError
	if errors.As(err, &be) {
		if be.TimedOut {
			return ReasonBuildTimedOut, be.Page
		}
		return ReasonBuildFailed, be.Page
	}
	var pe *publisherError
	if errors.As(err, &pe) {
		return pe.reason, ""
	}
	return ReasonOther, ""
}

const maxPagePath = 2048

// safePagePath returns path when it is a site-relative page path safe to show,
// and "" otherwise. An ANSI colour code, another control character or a format
// character such as a bidi override makes it empty rather than being
// stripped, so nothing beyond a plain path survives. A backslash is refused
// too: browsers read "/\" in a link as "//", another host.
func safePagePath(path string) string {
	if len(path) == 0 || len(path) > maxPagePath || path[0] != '/' || (len(path) > 1 && path[1] == '/') {
		return ""
	}
	for _, r := range path {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\\' || r == unicode.ReplacementChar {
			return ""
		}
	}
	return path
}

// NetlifyFailureReason exposes only a fixed reason attached by the host client.
func NetlifyFailureReason(err error) string {
	var pe *publisherError
	if errors.As(err, &pe) && strings.Contains(pe.reason, "Netlify") {
		return pe.reason
	}
	return ""
}
