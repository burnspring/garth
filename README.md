# Garth

**A coding agent for your team, on your own cluster.**

Someone opens a project, which is a git repository, and starts a session. The
agent works in a sandbox of its own, on a branch of its own; you review the
diff and merge it. Sandboxes hold no credentials and reach the network only
through Garth, to the destinations an administrator lists. What the agent
builds can be deployed to [Toft](https://gettoft.com).

Garth is one Go binary and SQLite. Sessions run on Kubernetes, one pod each,
through [agent-sandbox](https://github.com/kubernetes-sigs/agent-sandbox).

- **Manuals:** [burnspring.github.io/garth-docs](https://burnspring.github.io/garth-docs/)
  — for the people using it and for administrators.
- **Site:** [getgarth.com](https://getgarth.com)

## Run it from source (k3s)

```bash
kubectl apply -f https://github.com/kubernetes-sigs/agent-sandbox/releases/download/v1.0.10/sandbox-with-extensions.yaml
docker build -t garth-session:0.5.0 sandbox/
docker save garth-session:0.5.0 | sudo k3s ctr images import -
kubectl apply -f deploy/k8s/single-node.yaml

go build -o garth ./cmd/garth
KUBECONFIG=$HOME/.kube/k3s.yaml ./garth
./garth local-admin enable      # prints the password for "admin", once
```

Garth listens on `127.0.0.1:8090`; put a reverse proxy with TLS in front of
it. `./garth -h` lists the settings, each with a `GARTH_*` variable. For a
cluster, `deploy/k8s/garth.yaml` and `control-plane.yaml`. The manuals' admin
guide covers both, and models, sign-in and the sandbox's network.

## Build it yourself

The web app's build in `web/static` is committed and embedded, so
`go build ./cmd/garth` needs no Node. To change the web app:

```bash
cd web/app && npm ci && npm run build
```

## Tests

```bash
go test ./...
(cd sandbox/shim && npm ci && npm test)
(cd web/app && npm ci && npm run typecheck)
```

## Reporting problems

A security vulnerability goes by email to **security@getgarth.com**, never to
a public issue — see `SECURITY.md`.

## License

Apache License 2.0 — see `LICENSE` and `NOTICE`. "Garth" is a name of
Burnspring's; a fork is welcome under a name of its own.
