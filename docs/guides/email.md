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
know. Sill then [uses `MAIL_FROM`](#when-the-mail-server-refuses-the-sender).

The change applies to the next mail that goes out, including mail that is already queued.

If someone else saved the sender after you opened the page, or you did in another tab, Sill refuses
your save, so that it doesn't undo theirs. What you typed stays in the form. **Reload settings** puts
the saved values in its place.

### Use an administrator's mailbox

Mail that can't be delivered comes back to the sender address, because Sill gives the mail server the
same address as the one people see. That way SPF and the [domain check](#check-the-domain) are about
the same domain. A mail that comes back usually holds the whole text, so whoever reads that mailbox can
see what was in it, links included. A link to reset a password or to join the admin works until
it is used or expires. So the address must be a mailbox that only administrators read. The same goes
for the address in `MAIL_FROM`.

### When the mail server refuses the sender

If the mail server refuses the saved address, Sill tries that mail once more with the name and address
in `MAIL_FROM`. The reply-to address stays. The Email page then says **Sender refused**, with the time
of the last refusal and the mail server's reply code. The message goes away when the mail server takes
a mail from the saved address, a test included, or when you save another address.

When the mail server took more than about 25 seconds to refuse, there isn't enough time left for a
second try. Sill then tries the mail again later.

Only an answer about the sender counts: one that names the address, calls its domain not verified,
says that you may not send from the address, or has the status code for a bad sender (`x.1.7` or
`x.1.8`), and a `550` or `553` right after Sill gives the address. When the mail server refuses the
recipient, the sign-in or the content, blocks your server or asks to try again later, Sill doesn't
change the sender. It tries the mail again later and lists it under
[Not delivered](#see-what-was-not-delivered).

Some providers take every mail and refuse the sender afterwards. Postmark, for example, lists such a
mail as a bounce. Sill can't see that, so look in your provider's log.

**Send me a test** never uses `MAIL_FROM` in place of a saved address, so it shows whether the mail
server takes that address.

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

The **Mails** tab lists every mail Sill can send. Three have a switch:

| Mail | API key |
| --- | --- |
| API token expires soon | `token.expiring` |
| New invite requested | `invite.renewal_requested` |
| Drafts left by agents | `drafts.digest` |

A switch counts for the whole site. When it is off, the notification still appears in the admin, and
mail that is queued but not sent yet is dropped. When it is on, a person's own notification preferences
still count. The list of agents' drafts goes only to people who turned it on, and has no notification in
the admin.

Mail that people need to sign in, or that is about the safety of their account, is always sent:

- Password reset
- Invitation
- Confirm a new address, and the notice to the old address
- Failed sign-ins, unless the person turned their own email off. It waits for the end of their quiet
  hours. A token with chosen scopes can't change either choice
- Sign-in after failed tries, whatever the person's own choices are
- Two-step reminder, which an administrator [sends to one person](admin.md#remind-someone)
- Two-step verification reset, to the person whose second step [an administrator removed](admin.md#help-someone-who-lost-their-device)

## Daily list of agents' drafts

Someone who wants to hear of the drafts that agents leave turns on **Daily list of drafts left by
agents** under **Notifications > Email preferences**. It is off until they do. Nobody else can turn it
on for them: not an administrator who is viewing the admin as them, and not a token with chosen scopes,
which can't turn all their email back on either. After a restore from the admin, it is off for everyone
who had it off just before.

The mail goes out at 08:00 in the time zone of the site's settings, or within the next five minutes.
After a server was down at that hour, it goes out once when the server is back. In someone's quiet
hours it waits until those end. When they turn it on before the server has prepared that day's mails,
which is a few minutes after 08:00 or when the server is back, the first mail comes that day.
Otherwise it comes the next day.

It lists the title, content type and agent of each draft, with a link to it in the admin:

- A draft counts as left by an agent while its last change came through an API token or a connected
  app. Once a person has saved it in the admin, it is out of the list. The **Agent drafts** numbers on
  the home page count the same way.
- The first mail has every such draft that waits. Later ones have those left or changed since the last
  mail.
- A draft saved less than a minute before the mail comes in the next one. When a backup or another long
  database transaction is running at that moment, so do all drafts saved since it began.
- People see the drafts that their entries list shows them. Authors and contributors get only their
  own.
- An approved draft is left out. So is one with changes requested, until the agent changes it again.
- The mail lists at most 50 drafts, the newest first, and says how many more there are.
- When there is no draft to list, no mail goes out.

Changes that an agent saves to an entry that is already live are not in the list, because Sill doesn't
record who left those.

Sill looks at a person's role, account and choice right before it sends the mail. It puts a space inside
a web or mail address in a title or in the name of an agent (`example. com`), so that the only links in
the mail are its own.

If the mail server takes the mail but its answer gets lost, Sill can't know whether the mail arrived.
It doesn't send that one again, and lists its drafts in the next day's mail.

## Preview a mail and send a test

**Preview** shows the subject and text of a mail, made by the same code that sends it, with made-up
names and links. Mail is plain text and in English, like the admin.

**Send me a test** sends that mail to the address of your own account, with `[Test]` before the
subject. It can't go to another address. You can send 5 tests in 10 minutes. When the mail server
refuses the test, the page shows the reason, also when it refuses the sender.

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
| The mail server refused the message | The reply code, in your mail server's log or your provider's |

Sill keeps the reply code but not the mail server's own words, neither here nor in its log, because
they can repeat the recipient or a link from the mail. Your mail server's log has them.

Sill doesn't process bounces. When your mail server takes a mail and another server returns it later,
the list stays empty, and the answer goes to the sender address. Look for it in
[that mailbox](#use-an-administrators-mailbox) or in your mail provider's own log.
