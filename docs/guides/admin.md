# Admin app

The admin app in `admin/` is a React app that signs editors in with the `cms_session` cookie and calls `/api/v1/admin`. This page covers what an editor sees when the session runs out, a page fails to load, or the admin is redeployed while a tab is open. It also covers staying signed in, login history, sign-in with Google Workspace, the writing brief, outline and focus keyword of the entry editor, the live preview, the daily mail about agents' drafts, how an administrator changes what a mail says, and how an administrator views the admin as another user.

## Return to the page after sign-in

Opening a signed-in admin page while signed out sends the browser to `/login?redirect=<path>`, where `<path>` is the page's path, query string and hash. Signed out on `/`, the browser goes to plain `/login`.

Every way of signing in returns to that path: a password, a password and a two-step code, and single sign-on with or without a two-step code. When single sign-on still needs a two-step code, the API's callback sends the browser to `/login?sso=two_factor&redirect=<path>`, so the code step returns there too. Choosing **Back** on the code step, or letting it expire, keeps `redirect` on the sign-in page.

The admin keeps a `redirect` value only when it is a path on the admin's own origin. These values fall back to `/`:

- a value that does not start with `/`, such as an absolute URL
- a protocol-relative path (`//host`), a backslash host (`/\host`) or a path whose dot segments resolve to one (`/.//host`)
- the sign-in page itself, in any case, percent-encoded or with a trailing slash (`/LOGIN/`, `/%6cogin`)

A backslash in the query string or hash is sent as `%5C`, because the API's single sign-on start refuses backslashes.

A single sign-on started with a return target on another origin in `OIDC_RETURN_ORIGINS` returns there when no code is needed. When a code is needed, the callback leaves `redirect` out and the code step ends on `/`.

## Stay signed in

The sign-in page and the dialog that opens when a session ends have a **Keep me signed in** checkbox. It is off each time the page opens, and applies to a password and to single sign-on, through the two-step code when one is needed. A passkey sign-in through the API can [ask for it too](../reference/api.md).

| | Without activity | At the latest |
| --- | --- | --- |
| Off | **Sign people out after** on the **Security** page | **Never keep a session longer than** on the same page |
| On | 30 days | 90 days |

When the **Security** page allows a longer time than the one in the second row, the longer time counts. A shorter time there does not end a kept session. A person whose role requires two-step sign-in still has to complete it to sign in. If the role starts to require it later, a kept session that was signed in without a second step goes back to the times on the **Security** page, at once or when the [days to set it up](#require-two-step-sign-in) are over.

An administrator can turn this off with **Allow people to stay signed in** on the **Security** page. The checkbox then disappears, and sessions that were kept before go back to the times on that page at once. Turning it on again later does not bring them back. No session that has ended opens again when these times get longer or a role stops requiring two-step sign-in. After an update from a version without the checkbox, the switch is on only where the session times are still the default, 2 hours without activity and 24 hours in all. Where an administrator changed them, shorter or longer, it is off until someone turns it on.

A kept session ends early like any other: at a password change or reset, when the account is deactivated, with **Sign out all other sessions** on the **Sessions** page, or with **Sign out** next to it in the list. Viewing the admin as another user ends when your own session does, and after 30 minutes at the latest. On a kept session the view also ends once the session has been idle for longer than the site policy allows, although you stay signed in.

Removing a passkey or an authenticator ends the other sessions signed in that way, kept or not. The session you remove it from stays open. Sill does not record which passkey signed a session in, so removing one passkey ends the sessions of all of them.

Sill does not ask the single sign-on provider again while a session is open. When someone leaves, deactivate their account in Sill as well as at the provider, or a session they kept can stay open for up to 90 days.

## Require two-step sign-in

Under **Two-step verification** on the **Security** page, an administrator chooses the roles that need a second step to sign in: an authenticator app or a passkey. The server needs [`TWO_FACTOR_ENABLED`](../reference/configuration.md) for this.

Below each role, the page shows how many of its active people have a second step, and links to the ones who don't. To see everyone without one, choose **Without a second step** above the list on the **Users** page.

### Give people time

**Days to set it up** is a number from 0 to 90. With 0, a person without a second step has to set one up at their next sign-in. With more, they sign in as before until their days are over. A banner on every page of the admin shows them the date and links to **Account security**.

The days count from the later of two times:

- when their role was first required to have a second step
- when they got the role, which for a new account is when the account was made

Other changes to these rules don't start the days again. Taking a role off the list and saving, then adding it again, does. More or fewer days move the date for everyone who is still waiting.

When a person's days are over, sign-in asks them to set up an authenticator app before they get in. A session they opened without a second step during those days ends then too, also when you shorten the days while it is open. One they opened before the role was required keeps the times on the **Security** page and loses the longer ones of **Keep me signed in**. API tokens and connected apps keep working.

### Remind someone

On the **Users** page, open the menu of a person without a second step and choose **Send two-step reminder**. The email holds their date, if they have one, and a link to **Account security**. Each person can get one reminder in 24 hours. The server has to [send email](email.md).

### Help someone who lost their device

A person who still has a recovery code can sign in with it and set up a new device. If they don't, another administrator can reset their two-step verification:

1. Make sure the request really comes from that person. After the reset, their password alone opens the account, unless their role needs a second step and their days are over.
2. On the **Users** page, open their menu and choose **Reset two-step verification…**
3. Enter your own password and choose **Reset**. An administrator who only signs in with single sign-on has no password and can't do this; another administrator with a password can, or `sill user reset-two-factor <email>` on the server.

This removes their authenticator app, their recovery codes and all their passkeys, and signs them out everywhere. Their password, API tokens and connected apps stay. They get an email about it if the server sends email. The server's log records who did it, as `auth.two_factor_reset`.

You can't reset your own two-step verification this way, unless your codes stopped working because the server's key changed. Ask another administrator, or run `sill user reset-two-factor <email>` on the server.

## Check who tried to sign in

**Login history** in the account menu lists every sign-in attempt on your account, with the time, the result, the method, the device and the IP address. Filter it by result, method and dates; the totals above the list count everything the filter matches. **Download CSV** saves the same attempts, the newest 10,000 at most, with times in UTC. The server keeps the history for [`SESSION_RETENTION`](../reference/configuration.md), 90 days by default. It does not look up a location for an address.

Five failed sign-ins on your account within 15 minutes open an alert at the top of the page. When **Pause sign-in after failed tries** on the **Security** page is set to fewer than five, that many are enough. Later attempts join the same alert for 24 hours, however far apart they are, and the alert says when one of them succeeded. You get a notification for the alert and a second one when a sign-in succeeds. When the server sends email, both go out by email too. The email about the failed sign-ins follows your email preferences and quiet hours. The one about a sign-in that succeeded after them is always sent, at once, even when you have turned email off, because whoever signed in could have changed those settings.

- If the attempts were yours, choose **It was me**. The alert closes, and five new failures open a new one. A sign-in that succeeded before you chose it is still reported.
- If they were not, change your password. That signs out every other session.

## Let a Google Workspace domain sign in

These rules let people who already have an account sign in with their Workspace address. The server needs Google as its provider first: set `OIDC_ISSUER_URL`, `OIDC_CLIENT_ID` and `OIDC_CLIENT_SECRET` as described in [Configuration](../reference/configuration.md).

1. Open **Security** as an administrator and find **Single sign-on**.
2. In **Allowed email domains**, enter every domain your people's email addresses use, one per line. Include secondary domains of the same Workspace.
3. Turn on **Connect existing accounts by verified email**.
4. Keep **Invite only** on, or turn it off to create an account for anyone in those domains the first time they sign in, with the **Role for new accounts** you choose.
5. Choose **Save**.

With Google, an address outside `gmail.com` and `googlemail.com` is connected to an existing account only when the Google account belongs to a Workspace. A personal Google account registered with a work address is not connected, also when **Allowed email domains** is empty. An administrator's account is never connected by email: administrators sign in with their password, a passkey, or a provider account that is already connected.

## Save after someone else signs in

Tabs of one browser share its session. When another user signs in while an entry is open in the editor or in quick edit, a save of the older text answers `This was typed as another user, so it was not saved.` The entry is unchanged and the text stays in the form. The same happens when an administrator starts or stops viewing the admin as another user between typing and saving.

## Page errors

When a route's loader, `beforeLoad` check or component throws, the admin shows a message with a **Retry** button instead of a blank page. An API error shows the `detail` from its problem response. Any other error, apart from a missing chunk after a deploy (below), shows `This page could not be loaded.` and does not show the JavaScript error text. **Retry** reruns the route loaders and renders the page again.

## Reload after a deploy

A deploy removes the old build's JavaScript and CSS chunks. A tab opened before the deploy fails when it asks for one of them, either through Vite's `vite:preloadError` event or a failed dynamic import that reaches the error screen. The admin then reloads the page once, which loads the new build.

The reload time is stored in `sessionStorage` under `cms.chunkReloadAt`, and the admin reloads at most once every 30 seconds, so a chunk that stays missing (the server is down, for example) does not reload the page in a loop. When a second chunk error comes within 30 seconds, or `sessionStorage` is blocked, the admin does not reload. The error screen shows `A new version of the admin is available. Reload to continue.` with a **Reload** button.

## Writing brief, outline and focus keyword

**Settings → Editorial** has a **Writing brief**: one plain text for the whole site, at most 2,000 characters, such as its voice, its audience and words to avoid. Whoever may change the settings edits it. The entry editor shows it folded above the title of an entry you can edit, and shows nothing while it is empty.

The **SEO** tab beside an entry holds two more aids:

- **Document outline** lists the headings of the body and of its page sections, as the site shows them. A heading that jumps a level, such as an H4 right after an H2, is marked **Skipped level**. Choose a heading to put the cursor in it.
- **Focus keyword**, under **Content analysis**, is the search phrase you write the entry for. The analysis checks where the page uses it. It is saved with the entry, its draft and its revisions, and each language has its own.

The writing brief and the focus keyword stay in the admin: the public site, its API, `llms.txt`, previews, webhooks and Markdown files do not have them.

## Live preview

The entry editor's Preview pane draws your unsaved edits with the active theme at desktop, tablet and phone widths. Nothing is saved: the draft lives in the memory of one API process and goes when it expires, when you sign out or when the session is revoked.

- **The link is a bearer link.** The pane's address (`/preview/lp_…/`) shows the draft to anyone who holds it for as long as the session that sent it stays signed in, up to 30 minutes after the last send. The open pane sends again every few minutes, so it does not run out while you read. Do not paste the address elsewhere.
- **Limits.** A draft over 512 KB is refused (`413`). One session holds at most 20 drafts, one editor's sessions together at most 8 MiB and the process at most 64 MiB. Past the draft limit that session's oldest drafts are dropped first; past a byte limit that editor's own oldest drafts are, from any of their sessions. Another editor's drafts are never dropped.
- **Several API processes need sticky sessions.** Drafts are not shared between processes, so route the admin's `PUT .../live-preview` and the renderer's preview requests to the same process, or the frame shows "not found".
- **Two tabs of one browser share one preview of the same entry.** The draft is keyed by the session and entry, not by the tab, so each pane can replace the fields the other one sent. The editor warns when it notices the entry open in another tab; use one tab for the live preview.
- If you lose the right to edit the entry while the pane is open, the frame says so (`403`) instead of showing the draft.

## Get a daily mail about agents' drafts

1. Open **Notifications** and choose **Email preferences**.
2. Turn on **Daily list of drafts left by agents** and choose **Save preferences**.

Each morning at 08:00 in the site's time zone, Sill then mails you the drafts that agents left since the last mail and that wait for a review. You get only drafts that your entries list shows you, and no mail when there are none. An administrator can turn this mail off for the whole site. [Email](email.md#daily-list-of-agents-drafts) says which drafts count.

## Change what a mail says

An administrator can replace the subject and text of any mail that Sill sends, such as the invitation or the password reset.

1. Open **Integrations > Email** and choose the **Mails** tab. **Edited** marks the mails that have their own text.
2. Choose **Edit text** next to a mail and write the subject and text. Names in braces, such as `{link}`, stand for what differs from mail to mail. The buttons under **Placeholders** put them in, and the ones marked **Required** can't be left out.
3. Compare with the preview, which follows what you type, and choose **Save text**.

To go back, choose **Restore the built-in text** in the same place. When you leave with unsaved changes, the admin asks first. [Email](email.md#change-what-a-mail-says) has the limits, who may change a text and what happens after an upgrade.

## View the admin as another user

An administrator can see the admin with another user's permissions, for example to find out why an editor cannot see a button.

1. Open **Users** and, on the **People** tab, open the user's row menu and choose **View as…**. The action is there only for active users who are not administrators.
2. Enter a reason of at most 500 characters. The banner and the log show it.
3. Choose **View as \<name\>**. Home opens with the user's permissions.

Only the current browser session changes. The user is not signed out, and their login history and **Last active** time do not change. Anything you save or publish while viewing as them is real and is recorded under their name; publishing runs [name you as well](caching-and-publishing.md#who-a-run-is-credited-to), except deploy hook runs, which show only the user.

Every admin screen shows a banner reading `Viewing as <name> (<reason>).` with an **Exit** button. **Exit** returns the session to your own account without signing in again. The session also returns to your account after 30 minutes, or when the user is deactivated, deleted or made an administrator. Signing out ends both the view and your own session. The view also ends when your own session expires.

While viewing as someone, you cannot change their password, two-step verification, passkeys, API tokens, email, profile, sessions, preferences, notifications, saved views or entries list columns, approve access for a connected app, or start viewing as someone else. The API answers those requests with 403.

### Read the View as log

The **View as log** tab on **Users** lists active and past views, newest first, 50 to a page. Its columns are **Administrator**, **Viewed as**, **Reason**, **Started** and **Ended**. The **Ended** column shows one of these labels, with the time unless the view is still active:

| Label | Meaning |
| --- | --- |
| **Active** | The administrator is still viewing as the user |
| **Exited** | The administrator chose **Exit** |
| **Signed out** | The administrator signed out, or their session was removed |
| **Timed out** | 30 minutes passed, or the session was idle for longer than the **Security** page allows |
| **User deactivated** | The user was deactivated, deleted or made an administrator |
