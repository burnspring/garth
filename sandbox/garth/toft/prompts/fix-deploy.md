---
description: Read the last failed Toft deploy's log, fix the cause and deploy again
argument-hint: "[app]"
---
The last Toft deploy failed. App: ${1:-the one in toft.toml}. Read its build log (`toft deployments list`, then the failed deployment's log), find the cause, fix it in the code and deploy again. Tell me what was wrong.
