package httpapi

import (
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/webhooks"
)

// webhookFor hides what follows the host in the endpoint's address from a
// caller who may only read, since receivers put tokens there.
func webhookFor(c fiber.Ctx, e webhooks.Endpoint) webhooks.Endpoint {
	if u, _ := auth.UserFromContext(c); !u.Has(auth.CapWebhooksManage) {
		e.URL = webhooks.MaskURL(e.URL)
	}
	e.LastError = webhookErrorFor(c, e.LastError)
	return e
}

// webhookErrorFor replaces an attempt's error for a caller who may only read:
// it can quote the receiver, which may repeat the address webhookFor hides, and
// name the server's DNS resolver.
func webhookErrorFor(c fiber.Ctx, text string) string {
	if u, _ := auth.UserFromContext(c); text != "" && !u.Has(auth.CapWebhooksManage) {
		return "Only people who manage webhooks can read the error."
	}
	return text
}

// readsPayloads reports whether the caller may read every entry, and so the
// payload of a delivery, which names one.
func readsPayloads(c fiber.Ctx) bool {
	u, _ := auth.UserFromContext(c)
	return u.Has(auth.CapEntriesRead) && u.Has(auth.CapEntriesEditAny)
}

// deliveryFor leaves out the payload unless the caller may read it, and the
// receiver's response, which can also echo the address webhookFor hides, unless
// they may manage webhooks too.
func deliveryFor(c fiber.Ctx, d webhooks.DeliveryDetail) webhooks.DeliveryDetail {
	if !readsPayloads(c) {
		d.Payload = nil
	}
	if u, _ := auth.UserFromContext(c); !readsPayloads(c) || !u.Has(auth.CapWebhooksManage) {
		d.ResponseBody = nil
	}
	d.Error = webhookErrorFor(c, d.Error)
	return d
}

func deliveryParam(c fiber.Ctx) (int64, error) {
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	if err != nil {
		return 0, fiber.NewError(fiber.StatusBadRequest, "invalid id")
	}
	return id, nil
}

func registerWebhookRoutes(adm fiber.Router, d Deps) {
	read := auth.RequireAny(auth.CapWebhooksManage, auth.CapIntegrationsRead)
	manage := auth.Require(auth.CapWebhooksManage)
	adm.Get("/webhooks", read, func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		list, err := d.Webhooks.List(c.Context(), limit, offset)
		if err != nil {
			return err
		}
		for i := range list {
			list[i] = webhookFor(c, list[i])
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Post("/webhooks", manage, idempotentCreate(d), func(c fiber.Ctx) error {
		in, err := bindBody[webhooks.Input](c)
		if err != nil {
			return err
		}
		e, err := d.Webhooks.Create(c.Context(), in)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: e.ID.String(), ObjectName: e.Name})
		return sendData(c, fiber.StatusCreated, e)
	})
	adm.Get("/webhooks/deliveries", read, func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		f := webhooks.Filter{Status: c.Query("status")}
		if raw := c.Query("endpoint_id"); raw != "" {
			if f.EndpointID, err = uuid.Parse(raw); err != nil {
				return webhooks.ValidationError{Msg: "endpoint_id must be a UUID", Field: "endpoint_id"}
			}
		}
		list, err := d.Webhooks.Deliveries(c.Context(), f, limit, offset)
		if err != nil {
			return err
		}
		for i := range list {
			list[i].Error = webhookErrorFor(c, list[i].Error)
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Get("/webhooks/deliveries/:id", read, func(c fiber.Ctx) error {
		id, err := deliveryParam(c)
		if err != nil {
			return err
		}
		delivery, err := d.Webhooks.Delivery(c.Context(), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, deliveryFor(c, delivery))
	})
	// Sending again shows the payload to whoever runs the address the endpoint
	// has at that time, so it needs what reading the payload needs.
	adm.Post("/webhooks/deliveries/:id/retry", manage, auth.Require(auth.CapEntriesRead), auth.Require(auth.CapEntriesEditAny), func(c fiber.Ctx) error {
		id, err := deliveryParam(c)
		if err != nil {
			return err
		}
		delivery, err := d.Webhooks.Retry(c.Context(), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusAccepted, delivery)
	})
	adm.Put("/webhooks/:id", manage, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		in, err := bindBody[webhooks.Changes](c)
		if err != nil {
			return err
		}
		e, err := d.Webhooks.Update(c.Context(), id, in, readsPayloads(c))
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: e.ID.String(), ObjectName: e.Name})
		return sendData(c, fiber.StatusOK, e)
	})
	adm.Delete("/webhooks/:id", manage, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		e, err := d.Webhooks.Delete(c.Context(), id)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: e.ID.String(), ObjectName: e.Name})
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Post("/webhooks/:id/enable", manage, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		in := struct {
			SendWaiting bool `json:"send_waiting"`
		}{SendWaiting: true}
		if len(c.Body()) > 0 {
			if err := c.Bind().Body(&in); err != nil {
				return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
			}
		}
		e, err := d.Webhooks.Enable(c.Context(), id, in.SendWaiting)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: e.ID.String(), ObjectName: e.Name})
		return sendData(c, fiber.StatusOK, e)
	})
	adm.Post("/webhooks/:id/disable", manage, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		e, err := d.Webhooks.Disable(c.Context(), id)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: e.ID.String(), ObjectName: e.Name})
		return sendData(c, fiber.StatusOK, e)
	})
	adm.Post("/webhooks/:id/rotate-secret", manage, idempotentCreate(d), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		e, err := d.Webhooks.RotateSecret(c.Context(), id)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: e.ID.String(), ObjectName: e.Name})
		return sendData(c, fiber.StatusOK, e)
	})
	adm.Delete("/webhooks/:id/previous-secret", manage, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := d.Webhooks.EndPreviousSecret(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Post("/webhooks/:id/test", manage, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		delivery, err := d.Webhooks.Test(c.Context(), id)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: strconv.FormatInt(delivery.ID, 10)})
		return sendData(c, fiber.StatusAccepted, delivery)
	})
}
