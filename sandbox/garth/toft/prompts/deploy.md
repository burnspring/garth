---
description: Deploy this project to Toft and give the URL
argument-hint: "[app]"
---
Deploy this project to Toft. App: ${1:-the one in toft.toml}. Use `toft deploy` (with `--app` if I named one), or `toft create --yes --link` if the app doesn't exist yet. Wait for the build, fix anything it reports and deploy again, then give me the app's URL as a link.
