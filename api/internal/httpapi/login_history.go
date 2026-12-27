package httpapi

import (
	"bytes"
	"encoding/csv"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

// registerLoginHistoryRoutes serves only the caller's own attempts and alerts.
func registerLoginHistoryRoutes(adm fiber.Router, d Deps) {
	adm.Get("/login-history", refuseOAuthToken, func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		f, err := loginHistoryFilter(c)
		if err != nil {
			return err
		}
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		history, err := d.Auth.ListLoginHistory(c.Context(), u.ID, f, limit, offset)
		if err != nil {
			return err
		}
		totals, err := d.Auth.CountLoginHistory(c.Context(), u.ID, f)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": history, "totals": totals, "export_limit": auth.LoginHistoryExportLimit})
	})
	adm.Get("/login-history/export", refuseOAuthToken, func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		f, err := loginHistoryFilter(c)
		if err != nil {
			return err
		}
		history, err := d.Auth.ListLoginHistory(c.Context(), u.ID, f, auth.LoginHistoryExportLimit, 0)
		if err != nil {
			return err
		}
		body, err := loginHistoryCSV(history)
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderContentType, "text/csv; charset=utf-8")
		c.Set(fiber.HeaderContentDisposition, `attachment; filename="login-history.csv"`)
		c.Set(fiber.HeaderCacheControl, "no-store")
		return c.Send(body)
	})
	adm.Get("/login-history/alerts", refuseOAuthToken, func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		alerts, err := d.Auth.ListSignInAlerts(c.Context(), u.ID, limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, alerts)
	})
	// Only a browser session may say "It was me": a stolen API token must not be
	// able to hide the attempts that go with it.
	adm.Post("/login-history/alerts/:id/dismiss", func(c fiber.Ctx) error {
		u, err := sessionCookieUser(c)
		if err != nil {
			return err
		}
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := d.Auth.DismissSignInAlert(c.Context(), u.ID, id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}

func loginHistoryFilter(c fiber.Ctx) (auth.LoginHistoryFilter, error) {
	var f auth.LoginHistoryFilter
	switch raw := c.Query("result"); raw {
	case "":
	case "signed_in", "failed":
		signedIn := raw == "signed_in"
		f.Success = &signedIn
	default:
		return f, fiber.NewError(fiber.StatusBadRequest, "result must be signed_in or failed")
	}
	if f.Method = c.Query("method"); f.Method != "" && !auth.ValidLoginMethod(f.Method) {
		return f, fiber.NewError(fiber.StatusBadRequest, "method must be one of "+strings.Join(auth.LoginMethods, ", "))
	}
	for _, bound := range []struct {
		name string
		dst  **time.Time
	}{{"from", &f.From}, {"to", &f.To}} {
		if raw := c.Query(bound.name); raw != "" {
			at, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return f, fiber.NewError(fiber.StatusBadRequest, bound.name+" must be an RFC 3339 time such as 2026-01-31T00:00:00Z")
			}
			*bound.dst = &at
		}
	}
	return f, nil
}

func loginHistoryCSV(history []auth.LoginHistoryEntry) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	rows := [][]string{{"time", "result", "method", "device", "ip_address", "user_agent", "provider_key", "provider_name"}}
	for _, e := range history {
		result := "failed"
		if e.Success {
			result = "signed_in"
		}
		row := []string{e.CreatedAt.UTC().Format(time.RFC3339), result, e.Method, e.Device, e.IPAddress, e.UserAgent, e.ProviderKey, e.ProviderName}
		for i, cell := range row {
			row[i] = csvText(cell)
		}
		rows = append(rows, row)
	}
	err := w.WriteAll(rows)
	return buf.Bytes(), err
}

// csvFormula finds where a cell could start with a formula. A program that
// splits on semicolons or tabs does not see the quotes around a cell as such, so
// each separator and line break inside one can start a cell too. It drops quotes
// and may drop spaces that come before the formula.
var csvFormula = regexp.MustCompile(`((?:^|[,;\t\r\n])[\s\p{Z}"]*)([=+\-@＝＋－＠])`)

// csvText keeps a spreadsheet from running client text as a formula. Anyone can
// put one in the User-Agent of a failed sign-in and wait for the owner's export.
func csvText(s string) string {
	return csvFormula.ReplaceAllString(s, "$1'$2")
}
