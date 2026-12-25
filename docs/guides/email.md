# Email

Sill sends mail to the people who work on a site: password resets, invitations and notifications. The
server's environment says how mail is delivered. **Integrations > Email** in the admin sets who it
comes from and which notifications send mail, and shows whether it arrives at your mail server.

## Turn email on

Set `MAIL_DRIVER=smtp`, `MAIL_FROM` and the `SMTP_` variables from the
[configuration reference](../reference/configuration.md), and restart the server. The host, user name
and password stay in the environment: Sill doesn't store them, and neither the admin nor the API shows
them. The Email page only says whether sending is set up, and with which driver.

While email is off, notifications stay in the admin, password resets and address changes don't work,
and you copy an invite link by hand. You can still save everything on the Email page. Sill uses it once
email is on.

## Who can do what

Reading and changing the email settings needs the `settings:manage` capability, which only
administrators have. An API token needs the `settings:manage` scope as well.

A token with chosen scopes can't save the sender, not even with `settings:manage`: mail that can't be
delivered, password reset links included, can come back to that address. Use the admin or a token
without scopes. Such a token can still change the switches and check the domain.

## Set the sender

On the **Sender** tab:

| Field | When it is empty |
| --- | --- |
| Name | The name in `MAIL_FROM` |
| Address | The address in `MAIL_FROM` |
| Reply-to address | Answers go to the sender address |
| DKIM selector | The domain check leaves out DKIM |

A name in a script such as Chinese, or full of emoji, takes more room in a mail than its character
count. Sill refuses a name that would not fit and asks for a shorter one.

Your mail server must be allowed to send for the address. Many providers refuse an address they don't
know, and the mail then shows up under [Not delivered](#see-what-was-not-delivered).

The change applies to the next mail that goes out, including mail that is already queued.

## Check the domain

**Check now** under **Domain check** looks up three DNS records that receivers use to decide whether mail from your
address is real:

| Record | Where Sill looks |
| --- | --- |
| SPF | The domain of the sender address |
| DKIM | `<selector>._domainkey.<domain>`, with the selector from the Sender tab |
| DMARC | `_dmarc.<domain>`, then up to four parent domains |

Each record gets one of these results:

| Result | Meaning |
| --- | --- |
| Found | The record is there and has the right form |
| Missing | There is no such record |
| Wrong | The record can't work as it is, for example two SPF records or a revoked DKIM key |
| Not checked | DNS didn't answer within 8 seconds, or there is no selector |

For a missing or wrong record, the page shows a value to set. Replace the parts in angle brackets with
what your mail provider gives you.

**Found** for SPF doesn't prove that the record covers your mail server, because Sill doesn't follow
the names in it. Compare it with what your provider asks for.

Sill keeps the last result and its time until you change the sender's domain or the selector. One
person can check 10 times in 10 minutes. The lookup asks DNS for TXT records only, and only for the
saved sender's domain.

## Choose which notifications send mail

The **Mails** tab lists every mail Sill can send. Two have a switch:

| Mail | API key |
| --- | --- |
| API token expires soon | `token.expiring` |
| New invite requested | `invite.renewal_requested` |

A switch counts for the whole site. When it is off, the notification still appears in the admin, and
mail that is queued but not sent yet is dropped. When it is on, a person's own notification preferences
still count.

Mail that people need to sign in, or that is about the safety of their account, is always sent:

- Password reset
- Invitation
- Confirm a new address, and the notice to the old address
- Failed sign-ins, unless the person turned their own email off
- Sign-in after failed tries, whatever the person's own choices are

## Preview a mail and send a test

**Preview** shows the subject and text of a mail, made by the same code that sends it, with made-up
names and links. Mail is plain text and in English, like the admin.

**Send me a test** sends that mail to the address of your own account, with `[Test]` before the
subject. It can't go to another address. You can send 5 tests in 10 minutes. When the mail server
refuses the test, the page shows the reason.

## See what was not delivered

The **Not delivered** tab lists the last 20 mails that your mail server didn't take, with the kind of
mail, a short reason, the time of the last try and whether Sill tries again. It names no recipient.
Sill removes a mail from the list a week after the last try. Tests are not listed.

The number after a reason is the mail server's reply code:

| Reason | What to check |
| --- | --- |
| Could not connect to the mail server | `SMTP_HOST`, `SMTP_PORT` and the host's firewall. Some hosts block outgoing mail ports |
| The mail server does not offer an encrypted connection | `SMTP_TLS` |
| The mail server refused the sign-in | `SMTP_USERNAME` and `SMTP_PASSWORD` |
| The mail server refused the sender address | The sender address, and whether your provider has confirmed its domain |
| The mail server refused the recipient | The address of the person or invite |

Sill doesn't process bounces. When your mail server takes a mail and another server returns it later,
the list stays empty, and the answer goes to the sender address. Use an address whose inbox someone
reads, or look in your mail provider's own log.
