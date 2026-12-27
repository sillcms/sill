# Email

Sill sends mail to the people who work on a site: password resets, invitations and notifications. The
server's environment says how mail is delivered. **Integrations > Email** in the admin sets who it
comes from, what each mail says and which notifications send mail, and shows which mail was not
delivered.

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

A token with chosen scopes can't save the sender or the text of a mail, not even with
`settings:manage`. Mail that can't be delivered, password reset links included, can come back to the
sender address, and people act on what a password reset or a sign-in alert tells them. Use the admin or
a token without scopes. A token with chosen scopes can't take a [mark](#marked-addresses) off an address
either. It can still change the switches, check the domain and read the texts, the marks and the mail that was not
delivered. Without `users:manage`, it doesn't get the addresses in them, nor the provider's reasons, which
can repeat an address. An administrator who is viewing the admin as someone else can't change any of it.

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

The change applies to the next mail that goes out, including mail that is already queued. The tab says when the sender was last changed and by whom. The name is missing when that user was deleted, or when the change is older than Sill's record of names.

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
mail as a bounce. Sill doesn't change the sender then, so look in your provider's log.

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
the admin. None of the three goes to a [marked address](#marked-addresses).

Mail that people need to sign in, or that is about the safety of their account, is always sent, also to
a marked address:

- Password reset
- Invitation
- Confirm a new address, and the notice to the old address
- Failed sign-ins, unless the person turned their own email off. It waits for the end of their quiet
  hours. A token with chosen scopes can't change either choice
- Sign-in after failed tries, whatever the person's own choices are
- Two-step reminder, which an administrator [sends to one person](admin.md#remind-someone)
- Two-step verification reset, to the person whose second step [an administrator removed](admin.md#help-someone-who-lost-their-device)
- Connected account added or removed, to the person whose account changed

## Change what a mail says

Every mail has a built-in subject and text, in English. To write your own, for example with the name of
your site or in another language:

1. On the **Mails** tab, choose **Edit text** next to the mail.
2. Change the subject and the text. **Preview** beside them shows the mail with made-up names and links
   while you type.
3. Choose **Save text**.

The list of mails then shows **Edited** next to it. The preview in the list, the test and the real mail
all use your text. Each mail has one text for everyone, whatever their language. Mail is plain text, so
there is no bold or HTML, but most mail programs turn a web address into a link. The notification in the
admin keeps the built-in words, and so does the mark `[Test]` before the subject of a test.

### Placeholders

A name in braces, such as `{link}` or `{inviter}`, stands for something that differs from mail to mail.
The editor lists the placeholders of the mail with what each one is. Choose one to put it where you last
typed. Sill refuses a text and says what is wrong when:

- it lacks a required placeholder:

  | Mail | Required in the text |
  | --- | --- |
  | Password reset, Invitation, Confirm a new address, Two-step reminder, Two-step verification reset, Failed sign-ins, Sign-in after failed tries | `{link}` |
  | Connected account added, Connected account removed | `{provider}`, `{email}` and `{link}` |
  | Address about to change | `{new_email}` |
  | API token expires soon | `{token}` |
  | New invite requested | `{invitee}` |
  | Drafts left by agents | `{drafts}` and `{preferences_link}` |

- it has a placeholder that the mail doesn't have, or a brace that belongs to none. Braces are only for
  placeholders;
- the subject has a link, a list or another placeholder that is only for the text;
- a link, or a placeholder with links in it, has something right before or after it. It needs a space
  or a line break on both sides, because a mail program takes a full stop or a quotation mark for a part
  of the address;
- the subject has more than 150 characters or a line break, or the text more than 5000 characters.

Sill puts in each value once and as it is: a name or a title that looks like a placeholder appears as
someone typed it. In a value that is one line, such as a name, a line break becomes a space. A subject
that gets longer than 250 characters with the values in it is cut off with `…`. When a placeholder is
alone on its line but for spaces or tabs and has nothing to show, such as `{note}` in an invitation without
a note, the line and the empty line after it are left out.

A text can't turn a mail off or change who gets it. The [switches](#choose-which-notifications-send-mail)
do that, for the mails that have one.

### When Sill reads the text

Sill reads the text of every mail at the moment it sends it. A change therefore also counts for mail
that is queued, that waits for the end of someone's quiet hours or that is tried again. The one
exception is a notification that was already waiting when you upgraded from a version without editable
texts: it goes out as it was written.

### Restore the built-in text

Choose **Restore the built-in text** in the editor and confirm. Your text is deleted. The mail follows
the built-in text again, with the changes that later versions of Sill make to it. While a mail is
edited, it doesn't get those changes.

The editor says when the text was last saved or restored and by whom, [with the same exception](#set-the-sender). If someone else saved or restored the text after you opened it, Sill refuses your save or restore. What
you typed stays in the form. **Reload text** puts the saved text in its place.

### A text that no longer fits

A later version of Sill can remove a placeholder that your text uses, or require one that it lacks. The
mail still goes out, with the built-in text. The list shows **Edited, not used** next to it, the editor
says what is wrong, and the server's log has a warning with the event `email.text_not_usable`, once for
each saved text until the server restarts. Correct your text or restore the built-in one.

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
names and links. [Your own text](#change-what-a-mail-says) is used where you saved one.

**Send me a test** sends that mail to the address of your own account, with `[Test]` before the
subject. It can't go to another address. You can send 5 tests in 10 minutes. When the mail server
refuses the test, the page shows the reason, also when it refuses the sender.

## See what was not delivered

The **Not delivered** tab lists the last 20 mails that were not delivered, with the kind of mail, a short
reason, the time and one of these states:

| State | Meaning |
| --- | --- |
| Trying again | Your mail server didn't take the mail. Sill tries again by itself |
| Given up | Your mail server didn't take the mail, and Sill has stopped trying |
| Returned | Your mail server took the mail, and it came back for good. Sill learns of this only from [a provider that reports it](#learn-of-returned-mail) |

A mail leaves the list after a week. The list shows the address of a returned mail and no other. A test
is in it only when it was returned.

For mail that your mail server didn't take, the number after the reason is the server's reply code:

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

## Learn of returned mail

A mail server can take a mail and find out later that nobody can deliver it. The answer then goes to
[the sender address](#use-an-administrators-mailbox), and Sill doesn't read that mailbox. If you send
through Resend or Mailgun, the provider can report returned mail to a webhook of Sill:

1. In Sill, open **Integrations > Email > Not delivered**. Under **Returned mail**, copy the webhook
   address of your provider. It starts with `ADMIN_URL`, and the provider must be able to reach it from
   the internet.
2. At the provider, add a webhook with that address and choose its events:

   | Provider | Events |
   | --- | --- |
   | Resend | `email.bounced`, `email.complained` and `email.suppressed` |
   | Mailgun | Permanent failures and spam complaints, for the domain that you send from |

3. Put the provider's secret in the server's environment and restart the server:

   | Provider | Variable | Value |
   | --- | --- | --- |
   | Resend | `RESEND_WEBHOOK_SECRET` | The signing secret of this webhook. It starts with `whsec_` |
   | Mailgun | `MAILGUN_WEBHOOK_SIGNING_KEY` | The HTTP webhook signing key of your Mailgun account, not an API key |

The page then shows **Secret set** next to the provider. Neither the admin nor the API shows the secret.
Without it, the webhook answers `404`.

A mail that comes back from then on is listed as **Returned**, with the reason that the provider gives.
Sill cuts a long reason off and takes links and codes out of it, because it can quote the mail. A report
of a delay or another temporary failure changes nothing.

Sill refuses a report that has no valid signature or was signed more than five minutes ago. If it
refuses every report, check the secret and the clock of the server.

While a secret is set, Sill keeps the address, kind and time of every mail it sends for 30 days, without
the subject or the text. It keeps a mail that came back at least until the mail leaves the list. A
report's reason is emptied a week after the report came, on the marked address too. Once the record of the mail is gone too, Sill
keeps only the report's id (the provider's name and its id for the report), for good, so that the same
report sent again changes nothing. It
ignores a report about any other mail, so other programs can use the same provider account. There is
one exception: when Resend reports a mail of another program to someone whom Sill mailed too, Sill takes the report for its own latest mail to that person.

### Marked addresses

Sill marks the address when a mail comes back for good, or when the person marks a mail from the site as
spam and the provider reports it. A marked address no longer gets the
[mails that have a switch](#choose-which-notifications-send-mail). The notifications still appear in the
admin, and mail without a switch, such as a password reset or an invitation, still goes out.

Administrators see the marks with their reasons under **Marked addresses** on the **Not delivered** tab,
and next to the person under **Users**, with a link to the mark. A mark has no time limit. It ends when:

- an administrator chooses **Take the mark off**. Do that once the mailbox works again. If a newer report
  has come in since you opened the page, Sill keeps the mark and shows the new reason;
- the person confirms a new address, unless another account has the old one or an open request to change
  to it. That also removes a mark that the new address had;
- the person's account is deleted, unless another account has the address or an open request to change
  to it. An expired request doesn't count. The record of the mails sent there still ends after 30 days,
  as above.

Mail that was held back because of a mark isn't sent afterwards. Drafts that wait are in the first daily
list after the mark is gone. Your provider can have its own list of addresses that it doesn't send to.
Take the address off that list too, or the next mail comes back and marks it again.
