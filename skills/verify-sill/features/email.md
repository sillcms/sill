---
id: email
sources: [admin/src/routes/_app/integrations_.email.tsx, admin/src/email.ts, admin/src/email-sender.tsx, admin/src/email-mails.tsx, api/internal/emailsettings/**, api/internal/httpapi/email.go]
last-verified: 7e8c8d1f 2026-12-25
---
# Email settings

Administrators set who the site's mail comes from, check the sender domain's DNS records, turn mails on and off, preview them, send themselves a test and see mail that was not delivered.

## Sub-features

- `email-sender` saves the sender's name, address, reply-to address and DKIM selector.
- `email-domain-check` looks up the sender domain's DNS records.
- `email-test` sends the previewed mail to the signed-in administrator.
- `email-refused` keeps the screen from other roles.

## How to get to it (user POV)

- Sidebar `Integrations`, then the email card, or `/integrations/email`. The `Mails` tab is `/integrations/email?view=mails`.

## Driving it with verify-sill

Preconditions:

- Start the stack with email on, written to the log: `MAIL_DRIVER=log MAIL_FROM=noreply@verify.test vs up`. A plain `vs up` has email off and shows no `Send me a test`.
- `vs doctor` passes.

- **Open.** `vs drive open /integrations/email --as admin`.
- **Save the sender.** `vs drive fill --role textbox --name Name --value "Verify News"`, `vs drive click --role button --name "Save sender"`, `vs drive expect --text "Sender saved."`. Cross-check: `vs drive api GET /api/v1/admin/integrations/email` has `"sender_name":"Verify News"`.
- **Domain check.** `vs drive click --role button --name "Check now"`, `vs drive expect --text "records found."`. The button then reads `Check again`.
- **Test mail.** `vs drive click --role tab --name Mails`, `vs drive click --role button --name "Preview Password reset"`, `vs drive click --role button --name "Send me a test"`, `vs drive expect --text "The test is in the server’s log."`.
- **Refused.** `vs drive open /integrations/email --as editor`, `vs drive expect --text "Your role cannot view the email settings"`.
- **Proof.** `vs drive shot --path email/sender.png` after the save.

The saved sender stays until `vs down`.

## Gotchas

- The domain check asks real DNS. `verify.test` has no records, so they read `Missing`.
- Saving with nothing changed is impossible: `Save sender` is disabled.
