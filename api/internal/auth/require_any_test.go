package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestRequireAny(t *testing.T) {
	cases := []struct {
		name string
		user *User
		want int
	}{
		{"no user", nil, fiber.StatusUnauthorized},
		{"role has the first capability", &User{Role: RoleAuthor}, fiber.StatusNoContent},
		{"scope grants only the second capability", &User{Role: RoleEditor, Scopes: map[Capability]bool{CapEntriesEditAny: true}}, fiber.StatusNoContent},
		{"scope grants neither", &User{Role: RoleEditor, Scopes: map[Capability]bool{CapEntriesRead: true}}, fiber.StatusForbidden},
		{"role has neither", &User{Role: RoleContributor}, fiber.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := fiber.New()
			app.Get("/", func(c fiber.Ctx) error {
				if tc.user != nil {
					c.Locals(userLocalsKey, tc.user)
				}
				return c.Next()
			}, RequireAny(CapEntriesPublishOwn, CapEntriesEditAny), func(c fiber.Ctx) error {
				return c.SendStatus(fiber.StatusNoContent)
			})
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.want)
			}
		})
	}
}
