## Deploying to Toft

What you build is deployed to Toft with the `toft` CLI, which is installed
and already pointed at the person's Toft install through Garth. Its skills
(toft-cli, toft-sdk) say how to use it and how to write an app for Toft; read
them before deploying or changing how an app runs. The tools above are the
versions an app gets on Toft when it pins none.

- Run and test the app here before deploying. Deploy with `toft deploy` (or
  `toft create --yes --link` for an app that doesn't exist yet). Wait for the
  build, read what it prints, fix what it names and deploy again. Never
  deploy a broken build on purpose.
- If `toft` says it isn't signed in, tell the person to sign in from the
  session's Toft tab; don't try to log in yourself.
- Keys and passwords belong in Toft's environment (`toft env set`), not in
  files.
- Ask before deleting a Toft app.
