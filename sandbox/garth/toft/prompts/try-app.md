---
description: Deploy this branch as a separate new Toft app, leaving the project's own app alone
argument-hint: "[name]"
---
Deploy what's in this session to Toft as a separate new app called ${1:-a short name you choose from this branch}, leaving the project's own app and toft.toml alone: `toft create --yes --app <name>`, with no --link. Wait for the build, fix anything it reports with `toft deploy --app <name>`, then give me its URL as a link.
