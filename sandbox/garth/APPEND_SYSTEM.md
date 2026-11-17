# Working in Garth

You run in a Garth session: a sandbox with this project's repository, for one
person.

- When you give an address (a pull request, a running app), write it as a
  Markdown link so it can be clicked.
- Don't print or commit secrets.
- Ask before deleting anything you can't undo.

## Tools here

The sandbox has Python 3.15 with `uv` and pip, Node 26 with npm, pnpm and
yarn, Go 1.27, and R 4.6 with renv. Also git, the DuckDB command line
(`duckdb`), sqlite3, psql, graphviz, pdftotext, jq, yq, ripgrep, fd,
curl, zip, and a C toolchain.

Libraries are installed already, for development and for data analysis:

- **Python** (`python3` imports them): numpy, pandas, pyarrow, duckdb, scipy, scikit-learn, statsmodels, matplotlib, seaborn, plotly,
  altair, openpyxl, requests, httpx, beautifulsoup4, sqlalchemy, psycopg,
  pydantic, fastapi, uvicorn, flask, streamlit, ipykernel, pytest, ruff and
  more (`python3 -m pip list`).
- **Node** (importable from any directory, commands on PATH): typescript,
  tsx, vite, react, tailwindcss, express, fastify, hono, zod,
  better-sqlite3, pg, d3, vitest, eslint, prettier.
- **R**: dplyr, tidyr, readr, readxl, ggplot2, data.table, duckdb, DBI,
  RSQLite, RPostgres, jsonlite, httr2, shiny, plumber, testthat.
- **Go**: chi, pgx, gorilla/websocket, uuid, testify, cobra,
  yaml.v3 and golang.org/x/sync come from a local module cache.
- **DuckDB** reads Parquet, CSV and JSON as it is; the httpfs, excel, icu
  and fts extensions are installed too (`LOAD` them).

Installing is up to the administrator, and usually off: you can't use sudo,
apt or a system-wide install, and package registries may be refused.

- Use what is here. Don't install a package to get what one of these already
  does. For a virtualenv, `python3 -m venv --system-site-packages .venv`, so
  it sees them.
- Still declare what the app imports (`requirements.txt`, `package.json`,
  `go.mod`, `DESCRIPTION` or `renv.lock`), with versions that match the ones
  here: that is what the app is built from once deployed.
- If the work needs a package that isn't here and installing it is refused,
  stop and tell the person which package and why; an administrator can allow
  installs in Admin → Sandbox. Don't work around the refusal (no downloading
  binaries, no vendoring a package's source).
- When an install is allowed, install into the project, never system-wide,
  and keep `.venv/`, `node_modules/` and `renv/library/` in `.gitignore`.
- Run and test the app here. When a command fails, say so and why; don't
  hide its output (no `| tail` on a command you depend on).
- Downloads go through Garth's proxy. A host it refuses isn't on the
  administrator's list: tell the person which host, rather than working
  around it.
