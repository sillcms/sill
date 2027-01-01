# Publish a static site to Cloudflare Pages

Cloudflare Pages can serve a Sill static export while Sill runs on your own computer. Each successful static build is uploaded to one existing Cloudflare Pages project. The computer only runs the editor server and the builds; visitors can reach the copy on Cloudflare while the computer is off.

The API image in the multi-service layout cannot run static builds, because it has neither Bun nor the `web/` site source. For that setup Sill has to run from a checkout. The one-container image carries both; see [One container](one-container.md#publish-to-cloudflare-pages).

## Before you start

You need:

- a checkout of the [Sill repository](https://github.com/sillcms/sill) on your own computer, with Go and Bun installed;
- PostgreSQL for Sill;
- a Cloudflare account;
- a public address for the site. Until you add your own domain this is the `pages.dev` address Cloudflare assigns to the project below.

Install the site dependencies once from the checkout:

```sh
cd web
bun install
```

## Create the Cloudflare token

An API token is a password for a program, limited to the access you choose. Sill uses it to upload the finished files. Give it no wider access than the upload needs:

1. Sign in to the Cloudflare dashboard and open **My Profile** → **API Tokens**.
2. Choose **Create Token**, then **Create Custom Token**.
3. Under **Permissions** pick **Account**, **Cloudflare Pages** and **Edit**. Add nothing else.
4. Under **Account Resources** pick only your account.
5. Create the token and copy it. Cloudflare does not show the whole token again.

Also copy the account id from the account overview or the dashboard's address bar. Keep the token and account id at hand for the admin step below; do not put them in `.env` for the admin-saved connection.

## Create the Pages project

Create a Direct Upload project yourself; Sill never creates one. Such a project cannot be switched to Git later. Cloudflare's [Direct Upload guide](https://developers.cloudflare.com/pages/get-started/direct-upload/) shows the dashboard steps.

Choose a lowercase project name, for example `example-site`. You can also create it with Wrangler from the checkout, with the token and account id in the command's environment:

```sh
cd web
CLOUDFLARE_ACCOUNT_ID=<account-id> CLOUDFLARE_API_TOKEN=<token> \
  ./node_modules/.bin/wrangler pages project create example-site --production-branch main
```

Cloudflare does not always use `https://example-site.pages.dev`: when that subdomain is occupied, the project receives a random suffix. Copy the exact project address Cloudflare shows for the project before configuring Sill. When the dashboard does not show it yet, make the first upload yourself and read the address there:

```sh
probe=$(mktemp -d)
printf '<h1>example</h1>' > "$probe/index.html"
CLOUDFLARE_ACCOUNT_ID=<account-id> CLOUDFLARE_API_TOKEN=<token> \
  GIT_DIR="$probe/no-git" ./node_modules/.bin/wrangler pages deploy "$probe" --project-name example-site --branch main
```

`GIT_DIR` points at a folder that does not exist, so the checkout's last commit is not sent with the upload.

Wrangler reports a deployment address such as `https://abc123.example-site-x7k.pages.dev`. The project address is that host without its first label, here `https://example-site-x7k.pages.dev`.

## Configure and start Sill

Copy `.env.example` to `.env` when you do not have one yet, then set these values in `.env`:

```sh title=".env"
DATABASE_URL=postgres://cms:<password>@localhost:5432/cms?sslmode=disable
SESSION_ENCRYPTION_KEY=<random-key>
SITE_URL=<project-address>
CMS_MEDIA_URL=http://localhost:8080
SITE_RENDER_MODE=static
PUBLISHERS=static,pages
STATIC_OUTPUT_DIR=./data/site
WEB_DIR=../web
```

Replace `<password>`, `<random-key>` and `<project-address>`. `<project-address>` is the exact `https://` address copied above, not a localhost address, because the static build writes it into canonical and absolute page URLs. Generate the session key with `openssl rand -hex 32`. Keep it unchanged: Sill uses it to encrypt the Cloudflare token it saves, and a different key cannot read that token.

`CMS_MEDIA_URL` is the front door's address on your computer. Builds read uploaded images from it. Without it they look at `SITE_URL`, the copy on Cloudflare, which does not have a new image yet, and the build leaves that image out.

Start the API from the checkout:

```sh
cd api
set -a
. ../.env
set +a
go run ./cmd/server
```

For the admin, create an administrator and start the admin development server as described in the [README](../../README.md).

## Connect Cloudflare Pages in the admin

Sign in as an administrator and open **Publishing**. On the **Connect a host** card:

1. Choose **Connect Cloudflare Pages**.
2. Paste the API token and the account id.
3. Choose **Check key**. Sill asks Cloudflare whether it accepts the token and lists the account's Pages projects. An account with none has to create one at Cloudflare first; then choose **Check again**. The token stays in the open dialog in your browser; nothing is saved yet.
4. Choose the project, by its name and address, and read the warning: publishing replaces what is online in that project now.
5. Choose **Connect**. Sill checks the token again and saves it encrypted. It is never shown or returned by the API.

A person whose role has only `integrations:read` can see the connection but cannot change it. Changing, replacing or removing it needs `integrations:manage`.

The first upload does not run by itself just because the connection exists. Use **Publish now** once and wait for it to finish. After that first successful publish started by hand, automatic publishing is on: later published changes are built and uploaded. Anyone who may publish the site can make that first publish, an editor included. Before it, the card explains why the automatic switch is not available.

**Publish now** belongs to the project connected when you press it. If someone disconnects it or connects another project before the upload starts, Sill uploads nothing and the history says why. Press **Publish now** again to publish to the project connected now.

The connection is to one Cloudflare project, not to its name. Sill checks the project directly before it starts the upload and again afterwards. A project that was deleted and created again under the same name is refused, or, when that happened during the upload, the publish is recorded as failed. In that second case the new project may already have received the files, because Wrangler finds the project by name.

When the card says that the project no longer exists or is not the one that was connected, creating it at Cloudflare is not enough: the new project has another id. Create it or pick another one, choose **Disconnect**, connect again as described above, and use **Publish now**.

**Replace key** checks a new token before it replaces the saved one. **Disconnect** first asks for confirmation; it deletes the saved token and stops publishing, while the files already on Cloudflare stay online until you remove them there. After either one, delete the old token at Cloudflare too if it is still active: neither step ends it there, which matters most when it may have leaked.

After a backup restore, from the admin or with `scripts/restore.sh`, publishing stays off until an administrator turns it on again from the card. This makes sure a restored token is not used before someone checks the connection.

If the card says the saved key can't be read, as when a copy runs with another `SESSION_ENCRYPTION_KEY`, choose **Replace key** and paste a new token. A restored connection then still waits for **Turn publishing on**.

### Environment configuration instead

An operator can still put `CLOUDFLARE_ACCOUNT_ID`, `CLOUDFLARE_API_TOKEN`, `CLOUDFLARE_PAGES_PROJECT` and `CLOUDFLARE_PAGES_BRANCH` in the server environment. While `PUBLISHERS` includes `pages`, that connection wins over the admin-saved one, and the Publishing card is read-only because only the server's configuration can change it. Do not keep the token in both places.

A publish that is still waiting when the server restarts with another project in its environment goes to the project configured then. If that is not what you want, wait until the history shows no running publish before you restart.

## Publish a change

Publishing works as it does in other static-mode installations:

1. Publish an entry or use **Publish now** in **Publishing**.
2. Wait for the build and upload to finish. The Cloudflare Pages card shows progress, then the online address.
3. Open the project address.

A change is online only after the publish wait, the static build and the upload finish; with the default wait this is at least 30 seconds, plus the build and upload time. `DEPLOY_DEBOUNCE` sets the wait, and the job queue can add a few seconds.

A retry of a failed upload uses that run's build while it is still the current build and the project and `SITE_URL` are unchanged; it does not build the site again. Retrying a successful publish, or a failure whose build is no longer current or whose project or site address changed, builds again. An upload is refused before it starts when the build has more than 20,000 files or a file larger than 25 MiB.

Cloudflare's edge cache can keep answering a removed file at its old address for up to a week. For eight days after a file leaves the build, the uploaded copy therefore redirects that address to a missing one, which leads to the site's 404 page; an address that returns sooner loses the rule. These rules are added only to the copy uploaded to Cloudflare, not to the build folder or `site.zip`.

Some removed addresses get no redirect and can answer until Cloudflare's cache forgets them: files under `_astro/`, pages removed before the first publish with this version of Sill, addresses that the format of `_redirects` can't express, and those beyond its limit of 2,000 rules. The server log counts the ones left out as `deploy.pages_removed_rules_left_out`. After taking down a page that nobody may read any more, open its old address and check.

## Delete earlier deployments

Each upload makes a new deployment, and Sill deletes none. Every deployment keeps an address of its own, such as `https://abc123.example-site.pages.dev`, with the pages as they were at that upload. Cloudflare keeps a project's 100 most recent deployments and its current production deployment; it deletes other deployments after 30 days.

After you unpublish something that must not stay readable, wait until the next upload has finished, then delete the older deployments. `wrangler pages deployment list` shows only the newest 25, so list them with Cloudflare's [API](https://developers.cloudflare.com/api/resources/pages/subresources/projects/subresources/deployments/methods/list/), which has pages. This needs `curl` and `jq`:

```sh
export CLOUDFLARE_ACCOUNT_ID=<account-id> CLOUDFLARE_API_TOKEN=<token>
printf 'Authorization: Bearer %s\n' "$CLOUDFLARE_API_TOKEN" |
  curl -sS -H @- \
    "https://api.cloudflare.com/client/v4/accounts/$CLOUDFLARE_ACCOUNT_ID/pages/projects/example-site/deployments?page=1" \
  | jq -r 'if .success then .result[] | "\(.created_on) \(.id) \(.url)" else .errors end'
```

Repeat it with `page=2`, `page=3` and so on until a page is empty, and note the id of each deployment made before that upload. Note them all before you delete the first one, because deleting moves the others to earlier pages. Then delete each from the checkout:

```sh
cd web
./node_modules/.bin/wrangler pages deployment delete <deployment-id> --project-name example-site
```

Wrangler asks you to confirm. Add `--force` for a deployment that has a branch alias. Cloudflare does not delete the latest deployment of a branch. A deleted deployment's address stops working.

After the last deletion, remove the token from the shell:

```sh
unset CLOUDFLARE_API_TOKEN
```

You can also require a sign-in for the deployment addresses: in the Cloudflare dashboard, open **Workers & Pages**, select the project, then **Settings** > **General** > **Enable access policy**. This protects only the deployment addresses, not the project's `pages.dev` address or your own domain.

## Use your own domain

Add the domain as a custom domain of the Pages project in the Cloudflare dashboard and follow its DNS instructions. Then change `SITE_URL` in `.env` to the domain's `https://` address and restart Sill. Use **Publish now** in **Publishing** so the next build writes the new address into the pages and uploads them.

## Stop publishing to Cloudflare Pages

When you switch the site to live, Sill uploads nothing more and deletes nothing at Cloudflare. The copy there stays online as last uploaded, including pages you unpublish afterwards, and **Publishing** says so in the Cloudflare Pages rows. Remove the copy or replace it in Cloudflare.

To remove it, delete the Pages project:

1. If the project has a custom domain, delete the domain's CNAME record for the project in the domain's **DNS** records first, then remove the domain under the project's **Custom domains**.
2. In the Cloudflare dashboard, open **Workers & Pages** and select the project.
3. Select **Settings** > **General** > **Delete project**.

To keep the project and its domain, replace the copy instead: put the page visitors should see in a folder and upload that folder with `wrangler pages deploy`, with `GIT_DIR` in front as in [Create the Pages project](#create-the-pages-project). Then delete the earlier deployments, as described in [Delete earlier deployments](#delete-earlier-deployments).

The notice covers only the project configured now: after `CLOUDFLARE_PAGES_PROJECT` changes, the old project's copy stays online too. An upload that Sill recorded as failed may still have reached Cloudflare.

After you remove `pages` from `PUBLISHERS`, **Publishing** no longer shows the Cloudflare Pages rows, but the copy stays online until you remove it.

## Visitor comments

Cloudflare Pages itself cannot accept the comment form's POST: it serves only files. A static export can link visitor comments to Sill only when the Sill front door is publicly reachable at a second origin. Configure `PUBLIC_INTERACTIVE_ORIGIN` as in [Comment forms in static mode](hosting.md#comment-forms-in-static-mode), keep the private renderer running, expose only the form endpoints and assets at that origin, restart Sill and republish the site.

The uploaded Pages copy then contains absolute links to the interactive origin. Those links fail while your computer or the front door is offline; the Pages copy itself stays online. Without `PUBLIC_INTERACTIVE_ORIGIN`, static output has no comment-form links.

## What this installation cannot do

Cloudflare Pages serves only the exported files. On the public Pages address:

- no new publish can run while your computer is off, because the API and the static build run there;
- visitor comments work only when `PUBLIC_INTERACTIVE_ORIGIN` exposes the Sill front door as described above; otherwise a static export does not show its form links;
- draft previews do not work, because previews need the live renderer.

The uploaded copy stays online while your computer is off. Editors can keep working when the computer is on, but new or changed pages reach visitors only after a build and upload finish.
