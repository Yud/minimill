# sandbox-1

A one-page app with one button. Minimill's end-to-end tests change it (for example the button's colour) and open pull requests here.

Tests: `npm test` (Node 23 or later, no dependencies).

CI (`.github/workflows/ci.yml`): every pull request runs the tests, then puts a Cloudflare preview of the branch at `https://pr-<number>-sandbox-1.<subdomain>.workers.dev`; closing it deletes the preview. A push to main deploys production. The repository needs the secrets `CLOUDFLARE_API_TOKEN` (Workers Scripts: Edit) and `CLOUDFLARE_ACCOUNT_ID`.
