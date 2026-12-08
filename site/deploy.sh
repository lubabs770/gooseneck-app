#!/bin/sh
# Publish public/ to Cloudflare (Worker "gooseneck-music", static assets only).
# Needs a logged-in wrangler (`npx wrangler login`).
set -e
cd "$(dirname "$0")"
npx -y wrangler deploy
