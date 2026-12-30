# Publish a static site to Cloudflare Pages

Cloudflare Pages can serve a Sill static export while Sill runs on your own computer. Each successful static build is uploaded to one existing Cloudflare Pages project. The computer only runs the editor server and the builds; visitors can reach the copy on Cloudflare while the computer is off.

The API image in the multi-service layout cannot run static builds, because it has neither Bun nor the `web/` site source. For that setup Sill has to run from a checkout. The one-container image carries both; see [One container](one-container.md#publish-to-cloudflare-pages).

## Before you start

You need:

- a checkout of the [Sill repository](https://github.com/sillcms/sill) on your own computer, with Go and Bun installed;
- PostgreSQL for Sill;
- an empty Cloudflare account;
- a public address for the site. Until you add your own domain this is the `pages.dev` address Cloudflare assigns to the project below.

Install the site dependencies once from the checkout:

```sh
cd web
bun install
```

## Create the Cloudflare token

Sill signs in to Cloudflare with an API token. Give it no wider access than the upload needs:

1. In the Cloudflare dashboard, open the API tokens page and create a custom token.
2. Give it the account permission **Cloudflare Pages: Edit**.
3. Limit the account resources to your account.
4. Create the token and copy it. Cloudflare does not show the whole token again.

Also copy the account id from the account overview in the dashboard.

The token and account id stay in the server's environment. They are not settings in the admin and are never returned by the admin API.

## Create the Pages project

Create the project yourself; Sill never creates one. Choose a lowercase project name, for example `example-site`, and run this from the checkout with the token and account id in the environment:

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

Wrangler reports a deployment address such as `https://abc123.example-site-x7k.pages.dev`. The project address is that host without its first label, here `https://example-site-x7k.pages.dev`. The branch in `--production-branch` and `CLOUDFLARE_PAGES_BRANCH` below must be the same for uploads to publish to the project address.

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
CLOUDFLARE_ACCOUNT_ID=<account-id>
CLOUDFLARE_API_TOKEN=<token>
CLOUDFLARE_PAGES_PROJECT=example-site
CLOUDFLARE_PAGES_BRANCH=main
```

Replace `<password>`, `<random-key>`, `<project-address>`, `<account-id>` and `<token>`. `<project-address>` is the exact `https://` address copied above, not a localhost address, because the static build writes it into canonical and absolute page URLs. Generate the session key with `openssl rand -hex 32`.

`CMS_MEDIA_URL` is the front door's address on your computer. Builds read uploaded images from it. Without it they look at `SITE_URL`, the copy on Cloudflare, which does not have a new image yet, and the build leaves that image out.

Start the API from the checkout:

```sh
cd api
set -a
. ../.env
set +a
go run ./cmd/server
```

For the admin, create an administrator and start the admin development server as described in the [README](../../README.md), sign in, and open **Publishing**. The first publish starts by itself when no build exists. Its upload appears in the **Cloudflare Pages** row after it finishes.

## Publish a change

Publishing works as it does in other static-mode installations:

1. Publish an entry or use **Republish site** in **Publishing**.
2. Wait for the build to finish and for the Cloudflare Pages row to show the upload time.
3. Open the project address.

A retry of a failed upload uses that run's build while it is still the current build and `CLOUDFLARE_PAGES_PROJECT` and `SITE_URL` are unchanged; it does not build the site again. Retrying a successful publish, or a failure whose build is no longer current or whose project or site address changed, builds again. An upload is refused before it starts when the build has more than 20,000 files or a file larger than 25 MiB.

## Delete earlier deployments

Each upload makes a new deployment, and Sill deletes none. Every deployment keeps an address of its own, such as `https://abc123.example-site.pages.dev`, with the pages as they were at that upload. Cloudflare keeps a project's 100 most recent deployments and its current production deployment; it deletes other deployments after 30 days.

After you unpublish something that must not stay readable, wait until the next upload has finished, then delete the older deployments. `wrangler pages deployment list` shows only the newest 25, so list them with Cloudflare's [API](https://developers.cloudflare.com/api/resources/pages/subresources/projects/subresources/deployments/methods/list/), which has pages. This needs `curl` and `jq`:

```sh
export CLOUDFLARE_ACCOUNT_ID=<account-id> CLOUDFLARE_API_TOKEN=<token>
curl -sS -H "Authorization: Bearer $CLOUDFLARE_API_TOKEN" \
  "https://api.cloudflare.com/client/v4/accounts/$CLOUDFLARE_ACCOUNT_ID/pages/projects/example-site/deployments?page=1" \
  | jq -r 'if .success then .result[] | "\(.created_on) \(.id) \(.url)" else .errors end'
```

Repeat it with `page=2`, `page=3` and so on until a page is empty, and note the id of each deployment made before that upload. Note them all before you delete the first one, because deleting moves the others to earlier pages. Then delete each from the checkout:

```sh
cd web
./node_modules/.bin/wrangler pages deployment delete <deployment-id> --project-name example-site
```

Wrangler asks you to confirm. Add `--force` for a deployment that has a branch alias. Cloudflare does not delete the latest deployment of a branch. A deleted deployment's address stops working.

You can also require a sign-in for the deployment addresses: in the Cloudflare dashboard, open **Workers & Pages**, select the project, then **Settings** > **General** > **Enable access policy**. This protects only the deployment addresses, not the project's `pages.dev` address or your own domain.

## Use your own domain

Add the domain as a custom domain of the Pages project in the Cloudflare dashboard and follow its DNS instructions. Then change `SITE_URL` in `.env` to the domain's `https://` address and restart Sill. Use **Republish site** in **Publishing** so the next build writes the new address into the pages and uploads them.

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
