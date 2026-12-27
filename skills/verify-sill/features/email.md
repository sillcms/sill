---
id: email
sources: [admin/src/routes/_app/integrations_.email.tsx, admin/src/email.ts, admin/src/email-sender.tsx, admin/src/email-change.tsx, admin/src/email-mails.tsx, admin/src/email-returns.tsx, admin/src/email-text.tsx, api/internal/emailsettings/**, api/internal/mailtexts/**, api/internal/httpapi/email.go]
last-verified: 8bc26bbd 2026-12-25
---
# Email settings

Administrators set who the site's mail comes from, check the sender domain's DNS records, turn mails on and off, change what they say, preview them, send themselves a test, see mail that was not delivered or came back, and take the mark off an address.

## Sub-features

- `email-sender` saves the sender's name, address, reply-to address and DKIM selector.
- `email-domain-check` looks up the sender domain's DNS records.
- `email-test` sends the previewed mail to the signed-in administrator.
- `email-text` changes the subject and text of one mail, and restores the built-in one.
- `email-returned` takes a provider's signed report, lists the mail under `Not delivered` and marks its address.
- `email-refused` keeps the screen from other roles.

## How to get to it (user POV)

- Sidebar `Integrations`, then the email card, or `/integrations/email`. The `Mails` tab is `/integrations/email?view=mails`, and the editor of one mail adds `&mail=<key>`, such as `&mail=invite`. The `Not delivered` tab is `/integrations/email?view=failures`; `&address=<address>` puts the mark of one address on top, which is where the link in the users list leads.

## Driving it with verify-sill

Preconditions:

- Start the stack with email on, written to the log: `MAIL_DRIVER=log MAIL_FROM=noreply@verify.test vs up`. A plain `vs up` has email off and shows no `Send me a test`.
- For returned mail, add a secret of your own to the same command: `RESEND_WEBHOOK_SECRET="whsec_$(printf 'verify-sill-webhook-key' | base64)"`.
- `vs doctor` passes.

- **Open.** `vs drive open /integrations/email --as admin`.
- **Save the sender.** `vs drive fill --role textbox --name Name --value "Verify News"`, `vs drive click --role button --name "Save sender"`, `vs drive expect --text "Sender saved."`, `vs drive expect --text "Last changed by Verify admin"`. Cross-check: `vs drive api GET /api/v1/admin/integrations/email` has `"sender_name":"Verify News"`.
- **Domain check.** `vs drive click --role button --name "Check now"`, `vs drive expect --text "records found."`. The button then reads `Check again`.
- **Test mail.** `vs drive click --role tab --name Mails`, `vs drive click --role button --name "Preview Password reset"`, `vs drive click --role button --name "Send me a test"`, `vs drive expect --text "The test is in the server’s log."`.
- **Text.** `vs drive open "/integrations/email?view=mails&mail=invite" --as admin`, `vs drive fill --role textbox --name Text --value "Hello"`, `vs drive click --role button --name "Save text"`, `vs drive expect --text "text must contain {link}"`. Then `vs drive fill --role textbox --name Text --value "Hello, join us: "`, `vs drive click --role button --name "Insert {link}"`, `vs drive click --role button --name "Save text"`, `vs drive expect --text "Text saved."`, `vs drive expect --text "Last changed by Verify admin"`. Cross-check: after `vs drive api POST /api/v1/admin/invites --body '{"email":"writer@verify.test","role":"editor"}'` the `email logged` line in the API log starts with `Hello, join us:`. `vs drive click --role button --name "Restore the built-in text"`, `vs drive click --role button --name Restore`, `vs drive expect --text "The built-in text is back."`.
- **Returned mail.** `vs drive api POST /api/v1/admin/invites --body '{"email":"gone@verify.test","role":"editor"}'` sends a mail. Then report it as Resend does, with the API URL that `vs up` printed:

  ```sh
  body='{"type":"email.bounced","data":{"to":["gone@verify.test"],"bounce":{"type":"Permanent","message":"550 No such user"}}}'
  at=$(date +%s)
  key=$(printf 'verify-sill-webhook-key' | xxd -p | tr -d '\n')
  signature=$(printf 'msg_1.%s.%s' "$at" "$body" | openssl dgst -sha256 -mac HMAC -macopt "hexkey:$key" -binary | base64)
  curl -s -w '%{http_code}\n' -H 'svix-id: msg_1' -H "svix-timestamp: $at" -H "svix-signature: v1,$signature" \
    --data-binary "$body" "$API_URL/api/v1/admin/integrations/email/webhooks/resend"
  ```

  It prints `OK200`; with another `svix-signature` it answers `401`. `vs drive open "/integrations/email?view=failures" --as admin`, `vs drive expect --text "550 No such user"`, `vs drive click --role button --name "Take the mark off gone@verify.test"`, `vs drive expect --text "Notifications go to gone@verify.test again."`. Cross-check: `vs drive api GET /api/v1/admin/integrations/email/marks` answers an empty list.
- **Refused.** `vs drive open /integrations/email --as editor`, `vs drive expect --text "Your role cannot view the email settings"`.
- **Proof.** `vs drive shot --path email/sender.png` after the save, `vs drive shot --path email/returned.png` after the report.

The saved sender stays until `vs down`.

## Gotchas

- The domain check asks real DNS. `verify.test` has no records, so they read `Missing`.
- `vs drive expect --role textbox` reads no typed value, so check a filled field by its preview or through the API.
- Saving with nothing changed is impossible: `Save sender` and `Save text` are disabled.
