# Node groups for Garth on EKS

The reference cluster is EKS with managed node groups. Two groups are
Garth's own; nothing else is scheduled on either.

| Group | Label | Taint | Runs |
|---|---|---|---|
| `garth-control-plane` | `garth/pool=control-plane` | `garth/control-plane=true:NoSchedule` | the control plane StatefulSet (`control-plane.yaml`) |
| `garth-sessions` | `garth/pool=sessions` | `garth/sessions=true:NoSchedule` | session pods, under gVisor (`garth.yaml`) |

Cluster add-ons (CoreDNS, the CNI, the ingress controller) run on a third,
general group. Don't add tolerations for either taint to anything else.

## Session nodes

- **gVisor.** Install `runsc` and register it with containerd as the `runsc`
  runtime handler (a launch template user-data step, or a DaemonSet
  installer limited to `garth/pool=sessions`). The `gvisor` RuntimeClass in
  `garth.yaml` points at it.
- **Instance metadata.** In the launch template:
  `MetadataOptions: {HttpTokens: required, HttpPutResponseHopLimit: 1}`.
  A pod's own network policy already refuses 169.254.169.254; the hop limit
  covers a process that escaped onto the host network.
- **Instance role.** Only what joining the cluster needs:
  `AmazonEKSWorkerNodePolicy`, `AmazonEC2ContainerRegistryReadOnly`, and the
  CNI's `AmazonEKS_CNI_Policy` (better: the CNI on IRSA, so not even that).
  Nothing for Bedrock, KMS, S3 or anything Garth uses.
- **A NetworkPolicy engine.** The VPC CNI's network policy agent
  (`enableNetworkPolicy: "true"`), or Calico. Without one the policies in
  `garth.yaml` and `control-plane.yaml` are ignored.

## Control plane node

- Same metadata options (hop limit 1). The control plane's AWS access is
  its service account's role (IRSA, `iam-control-plane.json`), never the
  node's.
- A `gp3` volume for `/data`. Snapshots of it hold sealed values only: without
  the KMS key they open nothing.

## Checking it

After applying, from a session:

```bash
touch /usr/x                    # fails: read-only root
dmesg | head -1                 # mentions gVisor
```

From a host-network test pod on a session node (tolerating the taint):
`curl -m 3 http://169.254.169.254/latest/meta-data/` gets no answer.

From a session pod, port 8090 on the control plane is unreachable; from a
pod in another namespace both 8090 and 8091 are. And:

```bash
kubectl auth can-i --list -n garth --as system:serviceaccount:garth-system:garth-control-plane
```

shows only the verbs in `control-plane.yaml`. Admin → System reports gVisor,
the read-only root and the node pool for each template.
