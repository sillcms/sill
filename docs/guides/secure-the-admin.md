# Secure sign-in and the admin

This guide helps an administrator decide who can reach the admin and how people sign in. It starts with settings for every site. Then it shows how to open the admin only from your company's network.

## Settings for every site

1. **Serve the admin over HTTPS only.** [Docker](deploy-docker.md#put-tls-in-front) and [One container](one-container.md) show a proxy that does this.
2. **Require two-step sign-in for administrators**, or for everyone. Choose the roles under **Two-step verification** on the **Security** page, and give people [days to set it up](admin.md#give-people-time).
3. **Prefer passkeys.** A passkey works only on the site it was made for, so a fake sign-in page can't use it. It needs `PASSKEYS_ENABLED`; see [Configuration](../reference/configuration.md).
4. **Keep at least two administrators**, each with their own second step. One can then [help the other](admin.md#help-someone-who-lost-their-device) after a lost phone.
5. **Give each person the smallest role that fits their work**, and each program its own API token.
6. **Remove access when someone leaves.** Deactivate the account in Sill as well as at your single sign-on provider: Sill doesn't ask the provider again while a session is open.
7. **Revoke API tokens nobody uses.** The **API tokens** page shows when each one was last used. [`TOKEN_MAX_LIFETIME`](../reference/configuration.md) sets a limit for all of them.
8. **Shorten the sessions** on the **Security** page if people use shared computers, and turn off **Allow people to stay signed in**.
9. **Look at Login history** from time to time. It lists each attempt on your account with its address. Administrators see changes by everyone in the [audit log](admin.md#read-the-audit-log).

## Choose who can reach the admin

A network rule is an extra lock. Keep the settings above also when the admin is private: someone inside the network can still have a stolen password.

| Your situation | Choose |
| --- | --- |
| People work from anywhere, and there is no VPN | A public admin with two-step sign-in for everyone |
| The company has a VPN with a fixed internet address | [Allow only that address](#allow-only-your-companys-addresses), in Sill or at the proxy |
| The server and your people are in one private network | [No public address for the admin](#give-the-admin-no-public-address) |
| The company uses a sign-in gateway | [Put the gateway in front](#put-a-company-gateway-in-front), then [require its pass](#require-your-companys-sign-in-gateway) |

## Know what has to stay open

Limit only the admin's address, the one in `ADMIN_URL`. These keep working for everyone, because visitors use the site's address:

- the public site and its media
- the public API and search
- the visitor comment form
- shared preview links

These use the admin's address, so they need the network too:

- links in invitation and password mails: people open them while connected to the VPN
- API tokens: a build server or script outside the network is refused, so add its address
- single sign-on: the provider sends the person's own browser back to the admin, so it works for people inside. The provider itself doesn't need access. Sill still has to reach the provider

Leave one address open if Resend or Mailgun [reports returned mail](email.md#learn-of-returned-mail) to Sill: the paths under `/api/v1/admin/integrations/email/webhooks/`. Sill accepts a report there only with the provider's valid signature.

The [MCP endpoint](mcp.md) belongs on a private address in every setup. Connecting an app over OAuth also uses `/oauth/authorize` and `/oauth/token` on the site's address. A rule at the proxy for the admin's address doesn't cover those two. Sill's own list does.

## Allow only your company's addresses

Ask your network team for the address your VPN uses **on the internet**, often called the egress or exit address. Ask for the IPv6 range too.

- **It must be fixed and belong to your company.** Many VPN services share one address between customers; allowing it lets in those customers as well.
- **It is not your computer's own address.** Addresses that start with `10.` or `192.168.`, and `172.16.` to `172.31.`, exist only inside a network. Use them only when the server is in that network too.
- **Be careful with addresses from `100.64.` to `100.127.`** This range, `100.64.0.0/10`, is [shared by internet providers](https://www.rfc-editor.org/rfc/rfc6598.html) for their own networks, so it doesn't identify a company. [Tailscale gives devices addresses from it](https://tailscale.com/docs/concepts/tailscale-ip-addresses) too. Allow it only when nothing but your tailnet can reach the admin's port.
- **All admin traffic must go through the VPN.** With a split tunnel, a person's browser may reach the admin from their home address and be refused.
- **Home and mobile addresses change**, so they make a poor list.

### Set the list in Sill

Sill can check the address itself, before anyone signs in. The list covers the admin, its sign-in page, API tokens, MCP and connecting apps. The public site, comments, preview links and the mail provider's reports stay open. Only administrators can change it.

1. [Check that Sill sees people's own addresses](#check-that-sill-sees-peoples-own-addresses). If you see the address of your proxy or CDN there, name it in `TRUSTED_PROXIES` first. Otherwise the list lets in everyone who comes through that proxy. Don't rely on a warning: Sill notices only a proxy that connects to it directly and sends `X-Forwarded-For` or `Forwarded`.
2. Connect to the VPN and open **Security** in the admin. The **Network access** card shows the address you are at.
3. Select **Add network**, and enter a name and the VPN's address or range. Add the IPv6 range the same way. For a build server, choose **API tokens only**: its address then can't be used to sign in.
4. Choose **Watch only** and save. Nobody is blocked yet. After a few working days, look at **Would have been blocked, last 7 days** and add what is missing.
5. Choose **Only from allowed networks** and save. Sill refuses the change if your own address isn't in the list.
6. Select **Keep it on** within 10 minutes. Without that answer, Sill goes back to the rule from before. Sill asks again after every change to the list while it is on.

People outside the list see a page that asks them to connect to the company network and shows their address. To find out whether someone could get in, enter their address under **Check an address**.

If nobody can get in any more, set `ADMIN_NETWORK_ACCESS=off` on every server of the site and restart Sill. The list stays stored but isn't applied. Correct it, remove the setting and restart again.

### Set the list at the proxy

The proxy refuses people before their request reaches Sill, so it also protects the admin's own pages and files. You can use both lists. Correct both when an address changes.

With Caddy as the proxy, replace the admin's block with this one. The addresses are examples:

```caddyfile title="Caddyfile"
admin.example.com {
	@outside {
		not remote_ip 203.0.113.0/28 2001:db8:42::/48
		not path /api/v1/admin/integrations/email/webhooks/*
	}
	respond @outside "Connect to the company VPN." 403
	reverse_proxy 127.0.0.1:8090
}
```

Remove the `not path` line if no mail provider reports to Sill. Port `8090` is the admin of the one-container setup; use your own admin's port.

[`remote_ip`](https://caddyserver.com/docs/caddyfile/matchers#remote-ip) compares the address that connects to Caddy. With a CDN or a load balancer in front of Caddy, every request has that service's address. Set the rule at that service, or configure Caddy's trusted proxies and use [`client_ip`](https://caddyserver.com/docs/caddyfile/matchers#client-ip).

Check it from both sides before you rely on it:

```sh
curl -sS -o /dev/null -w '%{http_code}\n' https://admin.example.com/login
```

The command prints `200` with the VPN on and `403` with the VPN off. Keep a way to the server that doesn't depend on the admin, such as SSH or your host's console, so that you can correct the list when an address changes.

## Keep the allowed networks in code

Keep the rule in the server's configuration when it should be reviewed with the rest of the infrastructure or shared by several installations. The configured rule replaces the rule stored in the admin when the server starts. The stored rule is not changed and applies again when the configuration is removed and the server restarts. Give every server of the site the same rule: a server without it applies the stored one.

First [check that Sill sees people's own addresses](#check-that-sill-sees-peoples-own-addresses). The server can't test a file for that when it starts, and a file that lists your proxy's address lets in everyone who comes through the proxy.

Write the rule as YAML, or as JSON with the same keys:

```yaml title="network-access.yaml"
version: 1
mode: on
networks:
  - name: Office VPN
    range: 203.0.113.0/28
  - name: Office VPN, IPv6
    range: 2001:db8:42::/48
  - name: Build server
    range: 198.51.100.4
    use: tokens
```

The ranges are documentation examples; replace them with your own. `use: tokens` admits only requests with a bearer token, such as a build server. Without `use`, a network admits people and tokens. The server checks the file when it starts and refuses to start on an unknown key, a duplicate key, a wrong value or a range that overlaps `TRUSTED_PROXIES`. [Network access in configuration](../reference/configuration.md#network-access-in-configuration) has the exact format.

For the Docker setup, put `network-access.yaml` beside `docker-compose.yml` and mount it read-only in the `api` service. A `compose.override.yaml` can do that:

```yaml title="compose.override.yaml"
services:
  api:
    volumes:
      - ./network-access.yaml:/run/network-access.yaml:ro
```

Set the path in `.env`:

```dotenv title=".env"
ADMIN_NETWORK_ACCESS_FILE=/run/network-access.yaml
```

When the host cannot add a file, set `ADMIN_NETWORK_ACCESS` to the same document instead. In a Compose override the variable can hold several lines:

```yaml title="compose.override.yaml"
services:
  api:
    environment:
      ADMIN_NETWORK_ACCESS: |
        version: 1
        mode: on
        networks:
          - name: Office VPN
            range: 203.0.113.0/28
```

Use the file or the variable, not both. The server reads either one only when it starts, so restart it after every change. With Compose, recreate the container because environment variables and mounts are fixed when it is created:

```sh
docker compose --profile app up -d --force-recreate api
```

The Security page then shows the rule and says that it comes from the server configuration. Nobody can change it there, and saving through the API answers `409`. Checking an address and the list of blocked attempts work as before.

Terraform can produce the document without a Sill provider. This example needs no provider at all:

```hcl title="main.tf"
variable "office_ranges" {
  type    = map(string)
  default = { "Office VPN" = "203.0.113.0/28", "Office VPN, IPv6" = "2001:db8:42::/48" }
}
locals {
  network_access = {
    version = 1
    mode    = "on"
    networks = concat(
      [for name, range in var.office_ranges : { name = name, range = range }],
      [{ name = "Build server", range = "198.51.100.4", use = "tokens" }],
    )
  }
}
output "json" { value = jsonencode(local.network_access) }
output "yaml" { value = yamlencode(local.network_access) }
```

Write its YAML output to the file the container mounts:

```sh
terraform init
terraform apply
terraform output -raw yaml > network-access.yaml
```

`terraform output -raw json` is accepted too. How the output reaches the host depends on the host: write it in a deployment step, or read it there and set `ADMIN_NETWORK_ACCESS`.

If a wrong file stops the server or locks everyone out, set `ADMIN_NETWORK_ACCESS=off` and restart the server (with Compose, use the recreate command above). If a Compose override holds the document in `ADMIN_NETWORK_ACCESS`, replace the whole entry there, its `|` included, with `ADMIN_NETWORK_ACCESS: "off"`: the override wins over `.env`. That value wins even when `ADMIN_NETWORK_ACCESS_FILE` is still set, so the broken file is not read; it also turns every network and gateway rule off while `off` is set. Correct or remove the configuration, remove `off`, and restart again.

## Give the admin no public address

Nobody outside can try to sign in when the admin has no address on the internet. Both container setups already bind the admin's port to the server itself, `127.0.0.1`. Leave it there, and don't add the admin's name to the public proxy.

People reach it in one of these ways:

- **Your own VPN or private network:** a proxy on the server listens only on the private address and sends the admin's name to the port.
- **Tailscale:** [`tailscale serve --bg 8090`](https://tailscale.com/docs/reference/tailscale-cli/serve) on the server gives the admin an HTTPS address that only devices in your tailnet can open. With `--bg` it keeps running in the background and comes back after a restart of the server. Tailscale Funnel is the opposite: it opens a service to the internet. Don't use it for the admin.
- **SSH**, for one or two administrators: see [Railway](deploy-railway.md#access-the-admin-api) for an example.

Set `ADMIN_URL` to the address people open, with `https://`, because the links in mails use it. For passkeys, set `WEBAUTHN_ORIGINS` to the same address and `WEBAUTHN_RP_ID` to its host name. A passkey made for another name stops working. Mail providers can't send reports to an admin without a public address.

## Put a company gateway in front

A gateway such as [Cloudflare Access](https://developers.cloudflare.com/cloudflare-one/access-controls/applications/http-apps/self-hosted-public-app/) or [Google Identity-Aware Proxy](https://docs.cloud.google.com/iap/docs/concepts-overview) asks people for their company account before a request reaches your server. It can also check the device and the network. People then sign in to Sill as usual: the gateway doesn't sign them in to Sill.

With Cloudflare Access, do it in this order:

1. Create the Access application for the admin's hostname, with a policy for the people who may enter. Cloudflare warns that a published application without one is open to anyone on the internet.
2. Connect the server with [Cloudflare Tunnel](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/). The tunnel connects outwards, so the server needs no open port for the admin.
3. If a mail provider reports to Sill, add `/api/v1/admin/integrations/email/webhooks/*` under **Public path overrides** in the application.
4. Close every other way to the admin. Then [require the gateway's signed pass in Sill](#require-your-companys-sign-in-gateway), so a way you missed does not go around the gateway.

The gateway also stops programs that send only a Sill API token, wherever they run. With Cloudflare Access, add a [policy with the action **Service Auth**](https://developers.cloudflare.com/cloudflare-one/access-controls/policies/common-policies/) for a [service token](https://developers.cloudflare.com/cloudflare-one/access-controls/service-credentials/service-tokens/). The program then sends the headers `CF-Access-Client-Id` and `CF-Access-Client-Secret` beside its Sill token.

## Require your company's sign-in gateway

A gateway protects the admin only while every request uses it. Somebody who finds the server's own address can often open the admin directly, whether the overlooked path is a public address or a private one the person can reach. Cloudflare Access and Google IAP put a signed pass on each request they let through. When Sill requires that pass, a direct request without it stops before Sill reads a password, API token, MCP request or OAuth credential.

People still sign in to Sill. The pass only proves that the request came through the gateway; it does not name a Sill account or replace two-step sign-in. Sill reads only the signed pass header, never the providers' unsigned email headers.

A pass stays valid until the time written in it, also when the gateway has ended that person's session or removed them in the meantime. Keep the session time at the gateway short, and deactivate the person on **Users** too when somebody leaves.

First put the gateway in front as described above.

### Turn it on in the admin

1. Open the admin through the gateway, at the address it protects.
2. Open **Security** as an administrator and find **Company gateway**.
3. Choose the gateway and enter its details. For Cloudflare Access that is the team domain and the application's Audience (AUD) tag, for Google the audience of the resource.
4. Select **Check my request**. Sill checks the pass on the request you are sending at that moment and says what is wrong when it doesn't fit. Only a request that passed offers **Turn on**.
5. Select **Watch only** first when programs use Sill too. Nobody is refused then, and the card lists who came without a pass during the last seven days.
6. After watching, select **Check my request** again. Select **Turn on**, and then **Keep it on** within ten minutes. Without that answer, Sill goes back to the rule from before. A change waits for an answer when it turns the gateway on, and whenever the allowed networks are on after it, turning the gateway off included. Every other change applies at once. When both are set up, both cards ask **Keep this change?**. One answer is always for the whole rule, and the card names it.

The rule can also come from a file or a variable on the server, as below. The card then shows it and can't change it.

### Cloudflare Access in the configuration

1. Copy the team host name, `<team>.cloudflareaccess.com`, and the Access application's 64-character Application Audience tag. Cloudflare's [JWT validation guide](https://developers.cloudflare.com/cloudflare-one/access-controls/applications/http-apps/authorization-cookie/validating-json/) describes both the pass and the tag.
2. Add a `gateway` mapping to the network access document with mode `watch`:

   ```yaml title="network-access.yaml"
   version: 1
   mode: off
   networks: []
   gateway:
     mode: watch
     provider: cloudflare_access
     team_domain: team.cloudflareaccess.com
     audience: 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
   ```

   Replace the team host name and audience with your own. If you use allowed networks too, keep them in `networks` and set the rule's own `mode` as before.
3. Restart Sill with `ADMIN_NETWORK_ACCESS_FILE` or `ADMIN_NETWORK_ACCESS`, as in [Keep the allowed networks in code](#keep-the-allowed-networks-in-code). In `watch` Sill lets requests through and counts a missing or bad pass with reason `gateway` in `GET /api/v1/admin/security/network-access/blocked`. Use the gateway for normal work and check that programs do the same.
4. Change the gateway mode to `on` and restart again. A request through the gateway continues; a request that reaches Sill without its signed pass answers `403` with `gateway_required`. A rule from configuration has no ten-minute confirmation wait, so the `watch` step is the safeguard.

### Google Identity-Aware Proxy in the configuration

1. Turn on IAP for the HTTPS resource that serves the admin and give the people who administer the site access in IAP. Google's [signed-headers guide](https://docs.cloud.google.com/iap/docs/signed-headers-howto) describes the pass and the audience to check.
2. Copy the audience exactly. It begins `/projects/<number>/` and continues with `global/backendServices/<id>`, `apps/<id>`, or `locations/<region>/services/<name>`.
3. Add it in `watch`, restart, and watch for requests without a pass as for Cloudflare Access:

   ```yaml title="network-access.yaml"
   version: 1
   mode: off
   networks: []
   gateway:
     mode: watch
     provider: google_iap
     audience: /projects/123456789012/global/backendServices/12345678901234567890
   ```

   Replace the audience with your own.
4. Change the gateway mode to `on` and restart again. A configured rule takes effect at once.

### Programs and connected apps

Every program needs a pass as well as its Sill credential. In Cloudflare Access, use a service token as described above; Access then signs the request with the service token's common name. For Google IAP, use the provider's machine credential configured for the program so IAP adds its signed pass. The Sill API token, MCP client or OAuth token still decides what the program may do.

A connected app that cannot send the gateway's pass stops working when gateway mode is `on`. This includes MCP clients and OAuth apps whose token exchange goes directly from their server to yours. Test each program in `watch` before turning the gateway on.

### Move to another gateway or application

A pass is valid for one application only, so a gateway that is `on` can't be changed straight to another one: Sill refuses the new application's pass, and the save refuses the old one's. Select **Watch only** under **Company gateway** first, open the admin through the new gateway, enter the new details, check your request and select **Turn on**. When Sill asks **Keep this change?** after **Watch only**, answer it, or the old gateway comes back after ten minutes. In the configuration, set `mode: watch` in the same way before you change the values. In watch mode Sill lets requests without a pass through, so keep the allowed networks on or the server's own address closed until the new gateway is `on`.

### The way back in

If the gateway settings are wrong and nobody can get in, set `ADMIN_NETWORK_ACCESS=off` on every server of the site and restart Sill. When the rule itself is in `ADMIN_NETWORK_ACCESS`, replace the whole document with `off`. The stored or configured rule is not applied while `off` is set. Select **Turn off** under **Company gateway** or correct the document, remove `off`, and restart again. Saving a gateway that is `on` still needs a request through it.

This check was built and tested with locally signed passes that follow the providers' published formats. It was not yet tried with a real Cloudflare Access or Google IAP account.

## Check that Sill sees people's own addresses

Sign-in limits, **Login history** and the session list use the address Sill sees. Behind a proxy that is the proxy's address, until you name the proxy in `TRUSTED_PROXIES`.

1. Sign in, and open **Login history** in the account menu.
2. Compare the newest address with the one your network team gave you.
3. If it is the proxy's address, such as `172.18.0.1`, set `TRUSTED_PROXIES` to that single address, for example `172.18.0.1/32`, and restart Sill. See [Docker](deploy-docker.md#put-tls-in-front) or [One container](one-container.md).

Never trust a whole network in `TRUSTED_PROXIES`. Every computer in it could then tell Sill any address it likes.

## When someone can't get in

| What they see | Cause | What to do |
| --- | --- | --- |
| "Connect to your company network", with their address | Their address isn't in the list in Sill | Connect to the VPN and select **Try again**. If it is on, compare the address shown with your VPN's. An administrator adds it only if it belongs to your company |
| The proxy's `403` text | Their address isn't in the list at the proxy | Connect to the VPN. If it is on, compare its exit address with the list |
| "Open the admin through your company's sign-in" | Their request reached Sill without the gateway's pass | Open the admin at the address the gateway protects. If they came that way, their sign-in there has ended: open the admin in a new tab, sign in again, then select **Try again** |
| "Sill can't check your company's sign-in" | The server could not get the gateway's public keys | Wait a minute and try again. If it stays, check that the server can reach the internet |
| The gateway's sign-in page again and again | The gateway's policy doesn't include them | Change the policy at the gateway |
| Sill's sign-in page refuses them | The network is fine; the account isn't | See [Help someone who lost their device](admin.md#help-someone-who-lost-their-device) |
| The admin opens, but passkeys fail | The address they opened isn't in `WEBAUTHN_ORIGINS` | Correct it and restart Sill |
