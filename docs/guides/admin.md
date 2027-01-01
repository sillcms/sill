# Admin app

The admin app in `admin/` is a React app that signs editors in with the `cms_session` cookie and calls `/api/v1/admin`. This page covers what an editor sees when the session runs out, a page fails to load, or the admin is redeployed while a tab is open. It also covers staying signed in, login history, sign-in with Google Workspace, the writing brief, outline and focus keyword of the entry editor, comment moderation, the live preview, the daily mail about agents' drafts, how an administrator changes what a mail says, how to make roles, and how an administrator views the admin as another user.

## Return to the page after sign-in

Opening a signed-in admin page while signed out sends the browser to `/login?redirect=<path>`, where `<path>` is the page's path, query string and hash. Signed out on `/`, the browser goes to plain `/login`.

Every way of signing in returns to that path: a password, a password and a two-step code, and single sign-on with or without a two-step code. When single sign-on still needs a second step, the API's callback sends the browser to `/login?sso=two_factor&redirect=<path>`, or to `sso=two_factor_passkey` when the person has to use a passkey, so that step returns there too. Choosing **Back** on the code step, or letting it expire, keeps `redirect` on the sign-in page.

The admin keeps a `redirect` value only when it is a path on the admin's own origin. These values fall back to `/`:

- a value that does not start with `/`, such as an absolute URL
- a protocol-relative path (`//host`), a backslash host (`/\host`) or a path whose dot segments resolve to one (`/.//host`)
- the sign-in page itself, in any case, percent-encoded or with a trailing slash (`/LOGIN/`, `/%6cogin`)

A backslash in the query string or hash is sent as `%5C`, because the API's single sign-on start refuses backslashes.

A single sign-on started with a return target on another origin in `OIDC_RETURN_ORIGINS` returns there when no code is needed. When a code is needed, the callback leaves `redirect` out and the code step ends on `/`.

## Stay signed in

The sign-in page and the dialog that opens when a session ends have a **Keep me signed in** checkbox. It is off each time the page opens, and applies to a password and to single sign-on, through the second step when one is needed. After single sign-on, the page that asks for a passkey shows the checkbox again, because the passkey starts a new session.

| | Without activity | At the latest |
| --- | --- | --- |
| Off | **Sign people out after** on the **Security** page | **Never keep a session longer than** on the same page |
| On | 30 days | 90 days |

When the **Security** page allows a longer time than the one in the second row, the longer time counts. A shorter time there does not end a kept session. A person whose role requires two-step sign-in still has to complete it to sign in. If the role starts to require it later, a kept session that was signed in without a second step goes back to the times on the **Security** page, at once or when the [days to set it up](#require-two-step-sign-in) are over.

An administrator can turn this off with **Allow people to stay signed in** on the **Security** page. The checkbox then disappears, and sessions that were kept before go back to the times on that page at once. Turning it on again later does not bring them back. No session that has ended opens again when these times get longer or a role stops requiring two-step sign-in. After an update from a version without the checkbox, the switch is on only where the session times are still the default, 2 hours without activity and 24 hours in all. Where an administrator changed them, shorter or longer, it is off until someone turns it on.

A kept session ends early like any other: at a password change or reset, when the account is deactivated, with **Sign out all other sessions** on the **Sessions** page, or with **Sign out** next to it in the list. Viewing the admin as another user ends when your own session does, and after 30 minutes at the latest. On a kept session the view also ends once the session has been idle for longer than the site policy allows, although you stay signed in.

Removing a passkey or an authenticator ends the other sessions signed in that way, kept or not. The session you remove it from stays open. Sill does not record which passkey signed a session in, so removing one passkey ends the sessions of all of them. You cannot remove a passkey when it is the last way you have to sign in.

## Connect a single sign-on account

**Account security** shows **Connected accounts** when a provider is configured, or while an account of a provider that is no longer configured is still connected. Choose **Connect \<provider\>**, enter your password, and finish at the provider in the same browser. At an OpenID Connect provider, the provider's email must be verified and allowed by the single sign-on rules, but it doesn't have to be your email in Sill. GitHub reads no email address; its username is shown instead.

Connecting never signs anyone in and never changes your email, name or role. It also doesn't make the provider the owner of your email address. You can connect one account at each configured provider. Connecting the same account again changes nothing except that a GitHub username is refreshed. An account that belongs to someone else is refused without saying whose it is.

**Disconnect** asks for your password again. It ends your trust in every browser and your other sessions that single sign-on may have started, and keeps this browser signed in. Sessions a trusted browser started end with that trust. A code or a passkey hides how a session started, so every other session that used one ends too. You can't disconnect the last way you have to sign in: keep a password, a passkey that works here, or an account of any configured provider. When the disconnected provider managed your email address, the address belongs to Sill again. Disconnecting does not block the account: while the single sign-on rules link accounts by verified email, signing in with a provider account that has your Sill email connects it again at the main provider, except for administrators. Changing or resetting your password disconnects every account too, so connect it again afterwards. Both connecting and disconnecting send the account safety email and appear in the audit log.

On **Security**, each single sign-on provider's name has the number of users with an account of that provider beside it.

Sill does not ask the single sign-on provider again while a session is open. When someone leaves, deactivate their account in Sill as well as at the provider, or a session they kept can stay open for up to 90 days.

## Sign in with GitHub

GitHub can be a connected sign-in provider beside the OpenID Connect providers, or the only provider. It signs in only an account already connected on **Account security**: it never creates an account, links one by email, accepts an invite or manages an email address. Sill reads only GitHub's numeric account id and username. The id identifies the account; a renamed username signs in to the same account, while another id under the same username is another account. No email address is read or stored, and the username is what connected accounts and audit rows show.

Register an OAuth app before turning it on:

1. In GitHub, open **Settings → Developer settings → OAuth Apps** and choose **New OAuth App**.
2. Enter the admin's public address as the homepage URL.
3. Enter `ADMIN_URL` + `/api/v1/admin/session/oidc/callback/github` as the authorization callback URL, exactly and without a trailing slash. For `ADMIN_URL=https://cms.example.com`, that is `https://cms.example.com/api/v1/admin/session/oidc/callback/github`.
4. Create the app, copy its client ID and generate a client secret.
5. Set `GITHUB_CLIENT_ID` and `GITHUB_CLIENT_SECRET` on the API server and restart it. Both are required together.

The sign-in page gets a **Sign in with GitHub** button. A person who has never connected GitHub first signs in another way, opens **Account security** and chooses **Connect GitHub**. GitHub does not count toward the five providers of `OIDC_PROVIDERS`. An OpenID Connect provider may use the key `github` there while GitHub sign-in is off; setting `GITHUB_CLIENT_ID` and `GITHUB_CLIENT_SECRET` as well stops startup until that key is renamed.

## Add further single sign-on providers

The provider of `OIDC_ISSUER_URL` is the main one. `OIDC_PROVIDERS` can add up to five further providers, each with its own sign-in button and a **Connect** button on **Account security** until the person connects an account there. GitHub is configured separately and does not count toward the five. Their settings and callback addresses are in [Configuration](../reference/configuration.md).

A further provider only signs in an account already connected to it. It never creates an account, links one by verified email, accepts an invite or starts managing an email address. When the same issuer was the main provider before, an account it already managed stays managed until that account disconnects; signing in with the further provider never changes the address. This keeps adding a provider from widening who can enter: the account holder first proves the Sill account and the provider account belong together, and the single sign-on policy's account creation and email linking stay decisions for the main provider alone.

## Require two-step sign-in

Under **Two-step verification** on the **Security** page, an administrator chooses the roles that need a second step to sign in: an authenticator app or a passkey. The server needs [`TWO_FACTOR_ENABLED`](../reference/configuration.md) for this, and `PASSKEYS_ENABLED` for passkeys.

Below each role, the page shows how many of its active people have a second step, and links to the ones who don't. To see everyone without one, choose **Without a second step** above the list on the **Users** page.

### Give people time

**Days to set it up** is a number from 0 to 90. With 0, a person without a second step has to set one up at their next sign-in. With more, they sign in as before until their days are over. A banner on every page of the admin shows them the date and links to **Account security**.

The days count from the latest of these times:

- when their role was first required to have a second step
- when they got the role, which for a new account is when the account was made
- when the second step they had [stopped counting](#choose-what-counts-as-a-second-step)

Other changes to these rules don't start the days again. Taking a role off the list and saving, then adding it again, does. More or fewer days move the date for everyone who is still waiting.

When a person's days are over, sign-in asks them to set up an authenticator app before they get in, or a passkey if that is all the site counts. A sign-in that waits for this set-up ends when the person sets up a second step in another browser. A session they opened without a second step during those days ends then too, also when you shorten the days while it is open. One they opened before the role was required keeps the times on the **Security** page and loses the longer ones of **Keep me signed in**. API tokens and connected apps keep working.

### Choose what counts as a second step

Under **What counts as a second step**, an administrator turns the authenticator app and the passkey on or off. At least one stays on, and both are on until someone changes it.

A person who only has the one you turn off counts as a person without a second step: in the numbers below the roles, in the **Users** filter and at sign-in. If their role needs a second step and they only have an authenticator app, sign-in keeps asking for its code until they have a method that counts. A recovery code does not work in its place, so someone who lost the app needs a reset by an administrator. While the **Days to set it up** run, counted from when you saved, the code lets them in without counting as the second step, and the request to set up the other one stays on screen; after the days, the code leads to that set-up before they get in. A passkey that stops counting still signs in only in place of the password, as below. If their role doesn't need one, their password alone signs them in from then on. Saving the rules again doesn't start those days again, and a password change or a reset that removes the old one doesn't end them early. Their app or passkey stays on their account and counts again if you turn it back on.

When those days are over, a session signed in with that method after you turned it off ends. One from before loses the longer times of [**Keep me signed in**](#stay-signed-in). So does every earlier session from a [trusted browser](#let-people-trust-a-browser), because Sill doesn't record which method the browser was trusted with.

- **Authenticator app off:** after the password, sign-in asks for the person's passkey and refuses one that belongs to another account. Recovery codes still work for someone who has them and a passkey.
- **Passkey off:** a passkey still signs in, but only in place of the password. A person with an authenticator app then enters its code. A person without one has to set it up when their role needs a second step and their days are over.

You can't turn the authenticator app off on a server without passkeys, or while administrators need a second step and no active administrator has a passkey. If the server's passkeys are turned off later, the authenticator app counts again, so that people can still sign in.

### Let people trust a browser

**Let people trust a browser for 30 days** is off until an administrator turns it on. The second step after a password then has a **Don't ask again on this browser for 30 days** checkbox, which is off each time. A person who ticks it signs in on that browser with only their password for the next 30 days. Signing in during that time doesn't make it longer. A person can trust 50 browsers; the next one ends the trust in the oldest.

The trust belongs to one person in one browser. A browser remembers it for the last person who ticked the box in it. Single sign-on asks for the second step every time, also on a trusted browser. Changing how you sign in asks a session from a trusted browser for the password first and then a code or a passkey: setting up the app or turning it off, new recovery codes, adding or removing a passkey, and connecting or disconnecting a single sign-on account. Someone who has neither an app nor a passkey enters only the password.

A session from a trusted browser also confirms it's you once in ten minutes before anything that gives lasting access: a new or rotated API token, allowing an app on the OAuth consent page, a password or email change, deleting the account, downloading a backup, starting a WordPress import, which creates accounts, or an administrator's change to users, invitations, roles, publishing permission, two-step verification, or the sign-in rules. When it is needed, the admin opens **Confirm it's you** over the page; after the proof, it sends what you first tried again. Cancel closes it without changing the form or saving anything. On the OAuth consent page, follow the link to **Account security**, use the same button there, and reload the consent page. **Deny** always works without the proof.

Sill asks for the second step again on all of a person's browsers when:

- their password is changed or reset
- they set up an authenticator app or turn it off, or remove a passkey, or an administrator resets their two-step verification
- they disconnect a single sign-on account
- an administrator saves a role for them or deactivates their account
- they choose **Sign out all other sessions**, which also ends the trust in the browser they use; without another session, use **Remove all** on **Account security**

It does so for everyone when an administrator turns this choice off or turns off a method under **What counts as a second step**, and after a [restore of a backup](backups.md).

**Account security** lists the browsers a person trusts, with the dates they were added and last used and the date the trust ends. **Remove** ends the trust in one browser and **Remove all** in all of them, without signing anyone out. The list isn't shown while the site doesn't allow trusted browsers, or while an administrator is viewing the admin as that person.

### Remind someone

On the **Users** page, open the menu of a person without a second step and choose **Send two-step reminder**. The email holds their date, if they have one, and a link to **Account security**. Each person can get one reminder in 24 hours. The server has to [send email](email.md).

### What a new password does to passkeys

A password reset or a password change removes a person's passkeys, unless their next sign-in asks for one: their role needs a second step, their days are over, and a passkey is the only second step they have. Then the passkeys stay, and the person signs in with the new password and a passkey. Until a passkey was used that way, it doesn't sign in alone. If the site stops asking for a second step before that, the person removes the passkey under **Account security** and adds it again.

After a password change, look at the list under **Account security** and remove a passkey you don't know. Someone who knew the old password may have added it. If they did so before the person had a second step of their own, the next sign-in asks for a passkey that the person doesn't have, and an administrator [resets their two-step verification](#help-someone-who-lost-their-device).

### Help someone who lost their device

A password reset doesn't help a person whose only second step is a passkey they lost.

A person who still has a recovery code can sign in with it and set up a new device. Only setting up an authenticator app gives recovery codes, so someone with only a passkey has none. If they don't, another administrator can reset their two-step verification:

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

## When changes go live

On a static site a change is online only some time after it was saved: Sill waits and then builds and uploads. The top bar, next to the notifications, shows on every screen what is waiting; a live site serves a change within seconds and shows nothing.

- **3 updates go live in 0:24** while changes wait for the next publish. The countdown runs in the browser towards the queued publish job's start and never counts past 0:00; the state itself always comes from the server. A publish by hand without a waiting change reads **Site publishes in 0:24**.
- **Publishing 3 updates…** while the build runs, with "1 more waits" or "N more wait" when further changes arrived during it.
- **All updates are live** for a few seconds when the publish has finished, then the status goes away. After a publish by hand without a change it reads **Site is live**. It stays while its list is open or the keyboard focus is on it.
- **3 updates are not live** when the newest publish failed; it stays until a publish succeeds. The list names the time of the next try when Sill makes one by itself.
- **3 updates wait for Publish now** while a publishing host is connected and automatic publishing to it is off. They go live with the next publish by hand.

One change reads "1 update". On a phone, and in the entry editor on all but very wide screens, the status is an icon with the number; on a phone the language button then shows only its code. Screen readers hear the state when it changes, never the countdown.

Choosing the status opens the changes, newest first: what changed, who did it and when, with a link to the entry when you may open it. Titles and names follow the publishing history's rules; what you may not read is counted as "1 more change" or "N more changes". At the bottom, **Publish now** starts a publish for people who may run one, and a **Publishing** link opens the publishing history for people who have that page. The status asks the server every 10 seconds on a static site and every 30 on a live one, more often around a publish, and never from a hidden tab; a publish, unpublish, trash, quick edit, bulk action or publish by hand in the same tab refreshes it at once.

## Writing brief, outline and focus keyword

**Settings → Editorial** has a **Writing brief**: one plain text for the whole site, at most 2,000 characters, such as its voice, its audience and words to avoid. Whoever may change the settings edits it. The entry editor shows it folded above the title of an entry you can edit, and shows nothing while it is empty.

The **SEO** tab beside an entry holds two more aids:

- **Document outline** lists the headings of the body and of its page sections, as the site shows them. A heading that jumps a level, such as an H4 right after an H2, is marked **Skipped level**. Choose a heading to put the cursor in it.
- **Focus keyword**, under **Content analysis**, is the search phrase you write the entry for. The analysis checks where the page uses it. It is saved with the entry, its draft and its revisions, and each language has its own.

The writing brief and the focus keyword stay in the admin: the public site, its API, `llms.txt`, previews, webhooks and Markdown files do not have them.

## Moderate comments

People who may moderate comments see **Comments** beside the entry lists, with the number waiting in **Pending**. The screen separates pending, approved, spam and trash comments and filters them by language, entry or exact email address. Opening a comment shows its full text, writer, address, entry and time, and the first comment when it answers one. Of an entry you may not open, the screen shows only the language. Approve, mark as spam or move to trash one comment or the selected rows of the present page. **Delete everything from this address** first names how many comments that address has in every state and warns that there is no undo.

**Settings → Editorial** turns visitor comments on, chooses the public content types they apply to and lists blocked words, one per line: a comment that contains one goes to spam. While comments are on for a type, a published entry of that type links **Leave a comment**, and each approved first comment links **Reply**. The form works without JavaScript at `/_comments/<entry id>/new`; every stored comment starts in Pending, or in Spam when a spam rule matches, and the thank-you page is the same either way. While a save or import holds an entry, at most four comments of one API process wait for it; another one is asked to be sent again in a moment instead of taking every database connection. While comments are on for a type, the entry editor's details have **Close comments** for one entry. Approved comments show below the entry on the public site, oldest first and up to 200, also after comments are turned off or closed for the entry; closing or switching comments off removes the links and the form, not the old comments. A static export has the links only when `PUBLIC_INTERACTIVE_ORIGIN` names the address where Sill serves the form; see [Comment forms in static mode](hosting.md#comment-forms-in-static-mode). Without it, the export shows the comments alone.

A comment stores the writer's display name, email address, text, entry, the comment it answers, its state and the times it was written and changed. The email address is normalized before it is stored, is shown only in the admin and is never in a public page, public API answer or log line. No visitor IP address is stored with a comment; the form's rate limiter keeps its client keys only in server memory, and request logs never include form fields. Spam and trash are deleted 30 days after entering that state. Pending and approved comments stay until a moderator moves or deletes them, the entry is deleted, or **Delete everything from this address** removes them; backup files keep their copy until `BACKUP_RETENTION` deletes the file.

## Live preview

The entry editor's Preview pane draws your unsaved edits with the active theme at desktop, tablet and phone widths. Nothing is saved: the draft lives in the memory of one API process and goes when it expires, when you sign out or when the session is revoked. A static site has no previews; see [Hosting](hosting.md).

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

## Make a role

Every site has four roles: administrator, editor, author and contributor. When none of them fits, such as for a reviewer who corrects everyone's texts and doesn't publish, an administrator makes another one.

1. Open **Users** and choose the **Roles** tab. It lists each role with what it may do and how many people have it.
2. Choose **New role**. To start from a role that is close, open its row menu and choose **Copy…** instead.
3. Enter a name and say what the role is for. The list of roles and the invite form show the description.
4. Tick what the role may do, and choose **Create role**. Ticking a permission also ticks the ones it needs.

You can then choose the role on the **People** tab, in an invite, and on the **Security** page. A copy of a role that has to use two-step verification doesn't have to until you choose it there too.

A role you make can't manage users, other people's API tokens, settings, webhooks, deploy hooks, backups, exports or imports. Those stay with administrators. With **Rebuild the site** it can republish the site and see the deploy history.

A role that may create and edit its own entries, but lacks **Publish, schedule and trash their own entries**, works like a contributor: its people edit their own drafts and send them for review. **Edit everyone's entries** covers published entries too. The site keeps showing the published version until someone who may publish puts the change live.

### Change or delete a role

**Edit…** and **Delete…** are in the row menu of the roles you made. The four built-in roles can only be copied.

A change counts from the next click of everyone who has the role, and from the next request of their API tokens. Nobody is signed out. If you take a permission away, their connected apps are disconnected. If you take publishing away, [what these people scheduled stops](../reference/api.md#entries-that-go-live-later), as when one person loses it. If someone else saved the role while you had it open, the form asks you to load their version first.

You can delete a role that nobody has. While people or open invites still have it, **Delete…** shows how many and links to them. When single sign-on gives the role to new people, choose another one on the **Security** page first.

## View the admin as another user

An administrator can see the admin with another user's permissions, for example to find out why an editor cannot see a button.

1. Open **Users** and, on the **People** tab, open the user's row menu and choose **View as…**. The action is there only for active users who are not administrators.
2. Enter a reason of at most 500 characters. The banner and the log show it.
3. Choose **View as \<name\>**. Home opens with the user's permissions.

Only the current browser session changes. The user is not signed out, and their login history and **Last active** time do not change. Anything you save or publish while viewing as them is real and is recorded under their name; publishing runs [name you as well](caching-and-publishing.md#who-a-run-is-credited-to), except deploy hook runs, which show only the user.

Every admin screen shows a banner reading `Viewing as <name> (<reason>).` with an **Exit** button. **Exit** returns the session to your own account without signing in again. The session also returns to your account after 30 minutes, or when the user is deactivated, deleted or made an administrator. Signing out ends both the view and your own session. The view also ends when your own session expires.

While viewing as someone, you cannot change their password, two-step verification, passkeys, trusted browsers, API tokens, email, profile, sessions, preferences, notifications, saved views or entries list columns, approve access for a connected app, or start viewing as someone else. The API answers those requests with 403.

### Read the View as log

The **View as log** tab on **Users** lists active and past views, newest first, 50 to a page. Its columns are **Administrator**, **Viewed as**, **Reason**, **Started** and **Ended**. The **Ended** column shows one of these labels, with the time unless the view is still active:

| Label | Meaning |
| --- | --- |
| **Active** | The administrator is still viewing as the user |
| **Exited** | The administrator chose **Exit** |
| **Signed out** | The administrator signed out, or their session was removed |
| **Timed out** | 30 minutes passed, or the session was idle for longer than the **Security** page allows |
| **User deactivated** | The user was deactivated, deleted or made an administrator |

## Read the audit log

The audit log records every successful write to the admin API and each approval of a connected app: who made it, whether they were [viewing the admin as someone else](#view-the-admin-as-another-user), whether the write came through a browser session, an API token, a connected app or an MCP client (with the token's or app's name), what happened, what it happened to and when. Reads, failed writes, previews and a person's own interface choices, such as the language, are not recorded. A bulk write is one row whose change count says how many items it touched, and saves of the same working draft within ten minutes, by the same person and in the same way, share one row with a count.

Only administrators read the log. In the admin it is **Settings → Audit log**, also linked from **Security**: rows are newest first, can be filtered by person, action, object kind, object and time, and **Download CSV** downloads the newest 10,000 rows the filters match. When two people share a name, the log shows the person's email after the name to a reader who may manage users. Other readers who may see names get the last characters of the person's id instead, as does everyone when the email is not found. The same goes for a person whose name contains such an email or id. The CSV ends with `actor_id` and `impersonator_id`, so it can tell those people apart. Over the API, `GET /api/v1/admin/audit-log` lists rows and `GET /api/v1/admin/audit-log/export` downloads the CSV. [The API reference](../reference/api.md) describes both.

The daily cleanup deletes rows older than [`AUDIT_LOG_DAYS`](../reference/configuration.md), 365 days by default, or archives them when [`LOG_ARCHIVE_DIR`](../reference/configuration.md) is set. A row stays when its user is deleted, without who wrote it. Rows about that person, such as a change of their role, keep their name until the cleanup. [Restoring a backup](backups.md) from the admin takes nothing out of the log; `scripts/restore.sh` puts back the log of the dump.

## Keep expired log rows as Parquet files

Set [`LOG_ARCHIVE_DIR`](../reference/configuration.md) to a private directory to keep expired rows as Parquet files before they leave PostgreSQL. The daily job archives `audit_log` rows after `AUDIT_LOG_DAYS`, `login_history` rows after `SESSION_RETENTION`, and `redirect_hit_days` and `not_found_events` rows after their fixed 30-day window. A whole UTC day is archived only when all of it is past retention, and the job runs once a day, so a row can stay in PostgreSQL up to two days longer than when archiving is off.

The files are `<LOG_ARCHIVE_DIR>/<table>/date=YYYY-MM-DD/part-<number>.parquet`, starting at `part-0.parquet`. A run never changes an existing file: when rows for the day are not exactly one of its parts, they go to the next free number. Deleting a user, deleting a redirect or restoring a backup can therefore put a row in two parts of a day, sometimes with different values. Directories are mode `0700` and files `0600`. A `login_history` file has `id`, `user_id`, `email`, `success`, `method`, `provider_key`, `provider_name` and `created_at`; it never has the IP address, client key or user agent. Timestamps are UTC microsecond timestamps, dates are Parquet dates, UUIDs are text, `impersonated` and `success` are `0` or `1`, and files use zstd compression. [`LOG_ARCHIVE_DAYS`](../reference/configuration.md) deletes every part file that many days after it was written, going by the file's modification time; the default `0` keeps files forever, and other files in the directory are left alone.

The server compares a day's rows with its part files byte by byte and never changes or repairs a part. Rows that meet a damaged part, or one written by another version of Sill, go to the next part, so the day can hold them twice. DuckDB stops at a damaged file, so move it away before you query the day.

The files hold personal data, including names and email addresses. Deleting a user changes nothing in files already written, so remove that person's rows from the files yourself when you have to. Rows leave PostgreSQL only after their file is safely on disk: while archiving keeps failing, for example on a full disk, or on storage without hard links, `login_history` rows stay past `SESSION_RETENTION` with their IP addresses, and the server log shows the error. A run lasts at most 30 minutes. The database work for one day of one table is stopped once it has used half of the time that is left, so a day that is too large leaves time for the other tables. It stays in PostgreSQL and the log names it. Another table goes first each day, and with it gets the most time.

The not-found log keeps [at most 5,000 paths](caching-and-publishing.md), also with archiving on. A path that drops out takes its daily counts with it, and those are not archived.

The files are not part of a Sill backup: copy the directory separately if you keep off-site backups. Archiving to S3 is not supported; the archive stays on local disk. Never put the directory under media storage or the public site.

One server archives at a time. With several API servers, use shared storage for the directory; without it each server keeps its own partial archive, as with `BACKUP_DIR`. When the directory disappears or is replaced while the server runs, for example because shared storage was unmounted, the job fails and the rows stay in PostgreSQL. It goes on by itself once the original directory is back; a new directory needs a server restart. DuckDB reads the files directly:

```sql
SELECT created_at, action, object_kind, object_name
FROM read_parquet('./data/log-archive/audit_log/date=*/part-*.parquet', hive_partitioning = true)
ORDER BY created_at;
```

Because a row can be in two parts, remove repeats when a query covers a whole day. Partition `audit_log` and `login_history` by `id`, `redirect_hit_days` by `(redirect_id, day)` and `not_found_events` by `(path, day)`. This audit query keeps one copy of each id:

```sql
SELECT created_at, action, object_kind, object_name
FROM (
    SELECT *, row_number() OVER (PARTITION BY id ORDER BY filename) AS rn
    FROM read_parquet('./data/log-archive/audit_log/date=*/part-*.parquet', hive_partitioning = true, filename = true)
)
WHERE rn = 1
ORDER BY created_at;
```

## Publishing

On **Publishing**, **Connect a host** offers **Cloudflare Pages** and **Netlify**.
Sill builds the finished site and uploads it to the connected host. Cloudflare needs an
account ID and a key limited to Pages; Netlify needs a personal access token that covers
every Netlify team its owner belongs to, except teams that require single sign-on
and that they did not allow. Follow [Publish to Cloudflare Pages](publish-to-cloudflare-pages.md)
or [Publish to Netlify](publish-to-netlify.md) to configure the server and connect a site.

The connected host's card shows its address, publishing state and any failure with the
next step. Use **Replace key** to change its saved key or **Disconnect** to stop uploads.
Neither ends the key at the host. If it is still active, delete it there as well.
The existing copy stays at the host until you remove or replace it there.

**Rebuild on another service** is for services that build the site themselves. Sill calls
the configured addresses after a publish to start their builds. Without a configured
hook, this is one line linking to the [deploy hooks guide](caching-and-publishing.md#deploy-hooks).
Hook addresses stay in the server configuration; choose a host at the top of the screen
to upload Sill's finished files.
