# The session image: Pi, git, the shim, and the toolchains of every app
# family Toft deploys, at the version an app gets when it pins none, so what
# runs here runs once deployed. Toft's runner images are the reference
# (toft/docker/runner/Dockerfile): Debian trixie; Python 3.15 through uv
# 0.13.6; Node 26 with npm 12; Go 1.27; R 4.6 from Posit's builds. When Toft
# moves a default, move it here. On top: the libraries for development and
# data analysis (DuckDB in every language), since sessions install nothing
# by default.

FROM golang:1.27-trixie AS go
FROM ghcr.io/astral-sh/uv:0.13.6@sha256:af22a52f5eafef3d78e551599d405c02df61919d18028f0cea8eda93bc9986d0 AS uv

# R from Posit's Debian 13 build, checked against the hash Toft's runner uses.
FROM debian:trixie-slim AS r-deb
ARG TARGETARCH
ARG R_VERSION=4.6.2
RUN set -eux; \
    apt-get update; apt-get install -y --no-install-recommends curl ca-certificates; \
    case "$TARGETARCH" in \
      amd64) sum=e8fe0cace604d1b44515522cde5440a0937301f2660f282f908cb1e0deef15e8 ;; \
      arm64) sum=1c4992e23c48a6846777b12b221e6333efb6c011e68ef88b797dc5512969e113 ;; \
      *) echo "no R build for $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    curl -fsSL -o /r.deb "https://cdn.posit.co/r/debian-13/pkgs/r-${R_VERSION}_1_${TARGETARCH}.deb"; \
    echo "$sum  /r.deb" | sha256sum -c -

FROM node:26-trixie-slim

# The tools an agent reaches for (and a person in the terminal: an editor,
# psql, graphviz, pdftotext), a C toolchain for packages that build
# native code (Python wheels, R packages, node-gyp), and the -dev libraries
# the common ones link against.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      git ca-certificates curl wget openssh-client \
      ripgrep fd-find jq yq less procps tini file tree unzip zip xz-utils bzip2 zstd sqlite3 \
      rsync bc gawk htop nano vim-tiny git-lfs make \
      postgresql-client graphviz poppler-utils \
      build-essential pkg-config \
      libssl-dev libffi-dev zlib1g-dev libcurl4-openssl-dev libxml2-dev \
      libpng-dev libjpeg-dev libfreetype-dev libfontconfig1-dev libharfbuzz-dev libfribidi-dev libsqlite3-dev \
 && ln -s /usr/bin/fdfind /usr/local/bin/fd \
 && rm -rf /var/lib/apt/lists/*

# Python 3.15 and uv. python3, python and pip are 3.15's, which is marked
# externally managed: a project gets its own environment (python3 -m venv
# .venv, or uv venv), as Toft builds one, and pip outside one says so.
COPY --from=uv /uv /uvx /usr/local/bin/
ENV UV_PYTHON_INSTALL_DIR=/opt/python UV_PYTHON_PREFERENCE=only-managed
RUN uv python install 3.15 \
 && py=$(uv python find 3.15) \
 && ln -sf "$py" /usr/local/bin/python3 && ln -sf "$py" /usr/local/bin/python \
 && ln -sf "$(dirname "$py")/pip3" /usr/local/bin/pip3 && ln -sf "$(dirname "$py")/pip3" /usr/local/bin/pip \
 && python3 -m venv /tmp/check && /tmp/check/bin/pip --version && rm -rf /tmp/check \
 && python3 --version

# Node 26 is the base image's; npm as Toft pins it, and pnpm and yarn, which
# Node no longer bundles.
RUN npm install -g 'npm@^12.2.1' pnpm yarn && npm cache clean --force

# Go 1.27.
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:$PATH
RUN go version

# R 4.6, with renv, which Toft restores an R app's library with. Packages
# come as Linux binaries from Posit's package manager, as Toft's builds get
# them (it serves binaries only to an R that names itself in the user agent).
COPY --from=r-deb /r.deb /tmp/r.deb
RUN apt-get update \
 && apt-get install -y --no-install-recommends /tmp/r.deb \
 && rm -rf /tmp/r.deb /var/lib/apt/lists/* \
 && ln -s /opt/R/4.6.2/bin/R /usr/local/bin/R && ln -s /opt/R/4.6.2/bin/Rscript /usr/local/bin/Rscript \
 && printf '%s\n' \
      'options(repos = c(CRAN = "https://p3m.dev/cran/__linux__/trixie/latest"))' \
      'options(HTTPUserAgent = sprintf("R/%s R (%s)", getRversion(), paste(getRversion(), R.version$platform, R.version$arch, R.version$os)))' \
      >> /opt/R/4.6.2/lib/R/etc/Rprofile.site \
 && Rscript -e 'install.packages("renv", lib = .Library)' \
 && Rscript -e 'library(renv); cat(R.version.string, "\n")'

# DuckDB's command line, at the version the Python, Node and R libraries
# below use, so one database file opens in all four.
ARG DUCKDB_VERSION=2.0.0
RUN set -eux; \
    case "$(dpkg --print-architecture)" in \
      amd64) sum=c6507206baf7793c6013dbd82368469a45f20dc0e17a6f92f204602f652ed2bc ;; \
      arm64) sum=859e1875d2a9515fbb4bf8871061437a14af82320da68c753f094c4b776348fe ;; \
    esac; \
    curl -fsSL -o /tmp/duckdb.tgz "https://github.com/duckdb/duckdb/releases/download/v${DUCKDB_VERSION}/duckdb-cli-linux-$(dpkg --print-architecture).tar.gz"; \
    echo "$sum  /tmp/duckdb.tgz" | sha256sum -c -; \
    tar -xzf /tmp/duckdb.tgz -C /usr/local/bin duckdb; rm /tmp/duckdb.tgz; \
    duckdb --version

# Sessions install nothing unless an administrator allows it (Admin →
# Sandbox → Project dependencies), so the libraries a project usually wants
# are here already, for development and for data analysis.
#
# Python: into the image's interpreter. `python3` imports them directly, and
# a venv made with --system-site-packages sees them.
RUN uv pip install --python /usr/local/bin/python3 --system --break-system-packages --no-cache \
      numpy pandas pyarrow "duckdb==${DUCKDB_VERSION}" scipy scikit-learn statsmodels \
      matplotlib seaborn plotly altair \
      openpyxl xlsxwriter pyyaml tabulate python-dateutil \
      requests httpx beautifulsoup4 lxml \
      sqlalchemy "psycopg[binary]" pydantic jinja2 rich tqdm pillow networkx \
      fastapi uvicorn flask gunicorn streamlit \
      ipykernel nbformat csvkit \
      pytest ruff \
 && python3 -c 'import duckdb, pandas, sklearn, matplotlib, streamlit; print("python libraries ok")'

# DuckDB's common extensions, which it otherwise downloads on first use
# (Parquet and JSON are built in). The shim links ~/.duckdb here.
RUN mkdir -p /opt/duckdb \
 && HOME=/opt/duckdb duckdb -c "INSTALL httpfs; INSTALL excel; INSTALL icu; INSTALL fts;" \
 && chmod -R a+rX /opt/duckdb

# Node: in /node_modules, which Node looks in last from anywhere under /, so
# `import express from "express"` works in a project with no node_modules of
# its own. Their commands (vite, tsc, vitest...) are on PATH.
RUN mkdir -p /opt/node-libs && cd /opt/node-libs && npm init -y >/dev/null \
 && npm install --no-audit --no-fund \
      typescript tsx @types/node vitest eslint prettier \
      vite @vitejs/plugin-react react react-dom tailwindcss @tailwindcss/vite \
      express fastify hono zod dotenv \
      better-sqlite3 pg csv-parse csv-stringify xlsx \
      d3 chart.js \
 && npm cache clean --force \
 && ln -s /opt/node-libs/node_modules /node_modules \
 && node -e 'require("express"); require("better-sqlite3"); console.log("node libraries ok")'
ENV PATH=$PATH:/opt/node-libs/node_modules/.bin

# R: Linux binaries from Posit's package manager, into R's own library.
RUN Rscript -e 'install.packages(c("dplyr", "tidyr", "readr", "readxl", "writexl", "ggplot2", "purrr", "stringr", "lubridate", "tibble", "data.table", "DBI", "duckdb", "RSQLite", "RPostgres", "jsonlite", "httr2", "shiny", "bslib", "DT", "plotly", "plumber", "testthat"), lib = .Library, Ncpus = 4)' \
 && Rscript -e 'for (p in c("dplyr", "ggplot2", "duckdb", "shiny")) library(p, character.only = TRUE); cat("R libraries ok\n")'

# Go: the downloaded zips of the modules Go services usually start with
# (unpacked, they would be six times the size). The shim points GOPROXY at
# them, so `go get` of one of these works with installs off.
RUN mkdir -p /tmp/gomods && cd /tmp/gomods && go mod init prefetch >/dev/null 2>&1 \
 && GOMODCACHE=/opt/go/mod GOFLAGS=-modcacherw go get \
      github.com/go-chi/chi/v5 github.com/jackc/pgx/v5 \
      github.com/gorilla/websocket github.com/google/uuid github.com/stretchr/testify \
      golang.org/x/sync golang.org/x/time gopkg.in/yaml.v3 github.com/spf13/cobra \
 && cd / && rm -rf /tmp/gomods \
 && find /opt/go/mod -mindepth 1 -maxdepth 1 ! -name cache -exec rm -rf {} + \
 && rm -rf /opt/go/mod/cache/vcs && chmod -R a+rX /opt/go/mod

# Pinned: Pi moved scope and major version within six months.
RUN npm install -g --ignore-scripts @earendil-works/pi-coding-agent@1.5.2 && npm cache clean --force

# toft, so a session can deploy what it builds to a Toft install. The public
# installer also writes the toft-cli and toft-sdk agent skills under $HOME;
# the shim hands those to Pi with --skill.
#
# The installer is fetched at one commit and checked against its hash before
# it runs, so the image is built from a script someone read, not from
# whatever the branch holds that day. To move it: read the new install.sh,
# then set both.
ARG TOFT_VERSION=0.10.0
ARG TOFT_INSTALLER_COMMIT=8e29dc07df02724dfa25bb27c32f87af0fb2f566
ARG TOFT_INSTALLER_SHA256=e0e0c72cdd02edc1cb060fdf728c30a3f80a27fa18247c195e18a326b5aff98a
RUN mkdir -p /opt/toft/.claude/skills \
 && curl -fsSL -o /tmp/toft-install.sh https://raw.githubusercontent.com/burnspring/toft-cli/${TOFT_INSTALLER_COMMIT}/install.sh \
 && echo "${TOFT_INSTALLER_SHA256}  /tmp/toft-install.sh" | sha256sum -c - \
 && HOME=/opt/toft sh /tmp/toft-install.sh --dir /usr/local/bin --version ${TOFT_VERSION} \
 && rm /tmp/toft-install.sh \
 && toft --version \
 && find /opt/toft -name SKILL.md

WORKDIR /opt/shim
COPY shim/package.json ./
RUN npm install --omit=dev --ignore-scripts && npm cache clean --force
COPY shim/shim.mjs shim/lib.mjs shim/term_pty.py ./
# Garth's standing instructions for the agent, and under toft/ its Toft ones
# and prompt templates (/deploy, /fix-deploy, /try-app, /toft-status,
# /toft-logs), used when an administrator has attached a Toft install.
COPY garth /opt/garth

# The session's user installs nothing. No sudo (the image has none), no
# setuid or setgid program (su, passwd, mount... lose the bit, and the pod
# forbids privilege escalation besides), and none of the system's software
# is its to write: it owns only its home and the workspace.
RUN find / -xdev -type f -perm /6000 -exec chmod ug-s {} + \
 && rm -f /opt/python/.lock \
 && ! command -v sudo

# uid 1000 is the image's "node" user; the workspace volume is fsGroup 1000.
USER 1000
RUN set -e; \
    if [ -n "$(find / -xdev -type f -perm /6000 2>/dev/null)" ]; then echo "a setuid program is left" >&2; exit 1; fi; \
    for d in /usr /usr/local/bin /usr/local/lib /usr/local/lib/node_modules /opt /opt/python /opt/node-libs /opt/R /opt/go /usr/local/go /etc /var/lib/dpkg; do \
      if touch "$d/.w" 2>/dev/null; then echo "uid 1000 can write $d" >&2; exit 1; fi; \
    done; \
    if find /usr /opt /etc -xdev -writable 2>/dev/null | grep -q .; then find /usr /opt /etc -xdev -writable | head >&2; echo "uid 1000 can write system files" >&2; exit 1; fi; \
    echo "the session user installs nothing"
WORKDIR /workspace
EXPOSE 7681
# tini as PID 1: it reaps the orphans terminals and the agent leave behind,
# and passes SIGTERM on to the shim.
ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["node", "/opt/shim/shim.mjs"]
