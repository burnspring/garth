// Package sandbox gives each session a pod through kubernetes-sigs/agent-sandbox.
//
// A session is a SandboxClaim on the warm pool; the controller hands over a
// running pod and reports its IP on the claim. Deleting the claim ends the
// pod and its workspace volume. The control plane holds no cluster objects of
// its own beyond the claims.
package sandbox

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
)

var claimGVR = schema.GroupVersionResource{Group: "extensions.agents.x-k8s.io", Version: "v1beta1", Resource: "sandboxclaims"}

type Client struct {
	dyn       dynamic.Interface
	disc      discovery.DiscoveryInterface
	namespace string
	pool      string
}

// New connects with kubeconfig, or — running in the cluster with no
// kubeconfig file — with the pod's service account.
func New(kubeconfig, namespace, pool string) (*Client, error) {
	var cfg *rest.Config
	var err error
	if _, statErr := os.Stat(kubeconfig); (kubeconfig == "" || statErr != nil) && os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		cfg, err = rest.InClusterConfig()
	} else {
		cfg, err = clientcmd.BuildConfigFromFlags("", kubeconfig)
	}
	if err != nil {
		return nil, fmt.Errorf("kubeconfig: %w", err)
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	disc, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &Client{dyn: dyn, disc: disc, namespace: namespace, pool: pool}, nil
}

// Claim asks for a pod. Labels name the session's project and user so a
// person reading the cluster can tell whose pod is whose.
//
// pool is the warm pool to take a pod from; with none, the claim names the
// template and the controller starts a pod for it (slower: no warm pod).
// Both empty means the default pool.
func (c *Client) Claim(ctx context.Context, name, pool, template string, labels map[string]string) error {
	spec := map[string]any{"warmPoolRef": map[string]any{"name": c.pool}}
	switch {
	case pool != "":
		spec = map[string]any{"warmPoolRef": map[string]any{"name": pool}}
	case template != "":
		spec = map[string]any{"sandboxTemplateRef": map[string]any{"name": template}}
	}
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "extensions.agents.x-k8s.io/v1beta1",
		"kind":       "SandboxClaim",
		"metadata":   map[string]any{"name": name, "namespace": c.namespace, "labels": toAny(labels)},
		"spec":       spec,
	}}
	_, err := c.dyn.Resource(claimGVR).Namespace(c.namespace).Create(ctx, obj, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return nil
	}
	return err
}

func toAny(m map[string]string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Address waits until the claim is Ready and returns its pod IP.
func (c *Client) Address(ctx context.Context, name string, timeout time.Duration) (string, error) {
	return c.AddressNoting(ctx, name, timeout, nil)
}

// AddressNoting is Address, telling note what the claim is waiting on
// whenever that is read (its Ready condition's reason), for the start-up
// the page shows.
func (c *Client) AddressNoting(ctx context.Context, name string, timeout time.Duration, note func(reason string)) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last string
	for {
		obj, err := c.dyn.Resource(claimGVR).Namespace(c.namespace).Get(ctx, name, metav1.GetOptions{})
		if err == nil {
			ready, reason := readyCondition(obj)
			ips, _, _ := unstructured.NestedStringSlice(obj.Object, "status", "sandbox", "podIPs")
			if ready && len(ips) > 0 {
				return ips[0], nil
			}
			last = reason
			if note != nil {
				note(reason)
			}
		} else if apierrors.IsNotFound(err) {
			return "", fmt.Errorf("sandbox claim %s is gone", name)
		}
		select {
		case <-ctx.Done():
			if last == "" {
				last = ctx.Err().Error()
			}
			return "", fmt.Errorf("sandbox %s not ready: %s", name, last)
		case <-time.After(time.Second):
		}
	}
}

func readyCondition(obj *unstructured.Unstructured) (bool, string) {
	conds, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, c := range conds {
		m, ok := c.(map[string]any)
		if !ok || m["type"] != "Ready" {
			continue
		}
		reason, _ := m["reason"].(string)
		msg, _ := m["message"].(string)
		if msg != "" {
			reason += ": " + msg
		}
		return m["status"] == "True", reason
	}
	return false, "waiting for the controller"
}

// Release deletes the claim, and with it the pod and its volume.
func (c *Client) Release(ctx context.Context, name string) error {
	bg := metav1.DeletePropagationBackground
	err := c.dyn.Resource(claimGVR).Namespace(c.namespace).Delete(ctx, name, metav1.DeleteOptions{PropagationPolicy: &bg})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

var (
	templateGVR = schema.GroupVersionResource{Group: "extensions.agents.x-k8s.io", Version: "v1beta1", Resource: "sandboxtemplates"}
	poolGVR     = schema.GroupVersionResource{Group: "extensions.agents.x-k8s.io", Version: "v1beta1", Resource: "sandboxwarmpools"}
)

// Template is a SandboxTemplate offered to sessions: one labelled
// garth/template (or the pool's own), described by its annotations.
type Template struct {
	ID          string
	Name        string
	Description string
	Image       string
	CPU         string
	Memory      string
	Disk        string
	Tools       []string
	Pool        string
	Warm        int
	WarmReady   int
	Runtime     string
	// The isolation the design promises, as the template sets it.
	InitKey      string // GARTH_INIT_KEY in the first container's environment
	ReadOnlyRoot bool   // every container's root filesystem
	OwnNodes     bool   // a node selector and a toleration: a node pool of its own
	HostAccess   bool   // hostNetwork, hostPID, hostIPC or a hostPath volume
}

// Templates lists the templates and their warm pools.
func (c *Client) Templates(ctx context.Context) ([]Template, error) {
	list, err := c.dyn.Resource(templateGVR).Namespace(c.namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	pools, err := c.dyn.Resource(poolGVR).Namespace(c.namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	poolFor := map[string]unstructured.Unstructured{}
	for _, p := range pools.Items {
		ref, _, _ := unstructured.NestedString(p.Object, "spec", "sandboxTemplateRef", "name")
		poolFor[ref] = p
	}
	var out []Template
	for _, t := range list.Items {
		pool, hasPool := poolFor[t.GetName()]
		if _, labelled := t.GetLabels()["garth/template"]; !labelled && !(hasPool && pool.GetName() == c.pool) {
			continue
		}
		a := t.GetAnnotations()
		tp := Template{ID: t.GetName(), Name: a["garth/name"], Description: a["garth/description"]}
		if tp.Name == "" {
			tp.Name = t.GetName()
		}
		if tools := a["garth/tools"]; tools != "" {
			for _, x := range strings.Split(tools, ",") {
				tp.Tools = append(tp.Tools, strings.TrimSpace(x))
			}
		}
		containers, _, _ := unstructured.NestedSlice(t.Object, "spec", "podTemplate", "spec", "containers")
		if len(containers) > 0 {
			if m, ok := containers[0].(map[string]any); ok {
				tp.Image, _ = m["image"].(string)
				envs, _, _ := unstructured.NestedSlice(m, "env")
				for _, e := range envs {
					if em, _ := e.(map[string]any); em != nil && em["name"] == "GARTH_INIT_KEY" {
						tp.InitKey, _ = em["value"].(string)
					}
				}
				tp.CPU, _, _ = unstructured.NestedString(m, "resources", "limits", "cpu")
				tp.Memory, _, _ = unstructured.NestedString(m, "resources", "limits", "memory")
			}
		}
		tp.Runtime, _, _ = unstructured.NestedString(t.Object, "spec", "podTemplate", "spec", "runtimeClassName")
		tp.ReadOnlyRoot = len(containers) > 0
		for _, ct := range containers {
			m, _ := ct.(map[string]any)
			ro, _, _ := unstructured.NestedBool(m, "securityContext", "readOnlyRootFilesystem")
			tp.ReadOnlyRoot = tp.ReadOnlyRoot && ro
		}
		sel, _, _ := unstructured.NestedStringMap(t.Object, "spec", "podTemplate", "spec", "nodeSelector")
		tols, _, _ := unstructured.NestedSlice(t.Object, "spec", "podTemplate", "spec", "tolerations")
		tp.OwnNodes = len(sel) > 0 && len(tols) > 0
		for _, f := range []string{"hostNetwork", "hostPID", "hostIPC"} {
			if b, _, _ := unstructured.NestedBool(t.Object, "spec", "podTemplate", "spec", f); b {
				tp.HostAccess = true
			}
		}
		vols, _, _ := unstructured.NestedSlice(t.Object, "spec", "podTemplate", "spec", "volumes")
		for _, v := range vols {
			if m, _ := v.(map[string]any); m != nil && m["hostPath"] != nil {
				tp.HostAccess = true
			}
		}
		vcts, _, _ := unstructured.NestedSlice(t.Object, "spec", "volumeClaimTemplates")
		if len(vcts) > 0 {
			if m, ok := vcts[0].(map[string]any); ok {
				tp.Disk, _, _ = unstructured.NestedString(m, "spec", "resources", "requests", "storage")
			}
		}
		if hasPool {
			tp.Pool = pool.GetName()
			r, _, _ := unstructured.NestedInt64(pool.Object, "spec", "replicas")
			ready, _, _ := unstructured.NestedInt64(pool.Object, "status", "readyReplicas")
			tp.Warm, tp.WarmReady = int(r), int(ready)
		}
		out = append(out, tp)
	}
	return out, nil
}

// WarmReady is how many pods in a warm pool (the default pool for "") are
// ready to be claimed.
func (c *Client) WarmReady(ctx context.Context, pool string) (int, error) {
	if pool == "" {
		pool = c.pool
	}
	p, err := c.dyn.Resource(poolGVR).Namespace(c.namespace).Get(ctx, pool, metav1.GetOptions{})
	if err != nil {
		return 0, err
	}
	ready, _, _ := unstructured.NestedInt64(p.Object, "status", "readyReplicas")
	return int(ready), nil
}

// Pool reports the default warm pool's size and how many pods are ready.
func (c *Client) Pool(ctx context.Context) (int, int, error) {
	p, err := c.dyn.Resource(poolGVR).Namespace(c.namespace).Get(ctx, c.pool, metav1.GetOptions{})
	if err != nil {
		return 0, 0, err
	}
	r, _, _ := unstructured.NestedInt64(p.Object, "spec", "replicas")
	ready, _, _ := unstructured.NestedInt64(p.Object, "status", "readyReplicas")
	return int(r), int(ready), nil
}

var (
	podGVR     = schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	metricsGVR = schema.GroupVersionResource{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "pods"}
)

// PodInfo finds the claim's pod (by its IP) and what it is using, from the
// metrics API when the cluster has one (k3s does).
func (c *Client) PodInfo(ctx context.Context, claim string) (string, string, int, int, error) {
	obj, err := c.dyn.Resource(claimGVR).Namespace(c.namespace).Get(ctx, claim, metav1.GetOptions{})
	if err != nil {
		return "", "", 0, 0, err
	}
	ips, _, _ := unstructured.NestedStringSlice(obj.Object, "status", "sandbox", "podIPs")
	if len(ips) == 0 {
		return "", "", 0, 0, fmt.Errorf("no pod yet")
	}
	pods, err := c.dyn.Resource(podGVR).Namespace(c.namespace).List(ctx, metav1.ListOptions{FieldSelector: "status.podIP=" + ips[0]})
	if err != nil || len(pods.Items) == 0 {
		return "", "", 0, 0, fmt.Errorf("pod not found")
	}
	pod := pods.Items[0]
	node, _, _ := unstructured.NestedString(pod.Object, "spec", "nodeName")
	cpu, mem := 0, 0
	if m, err := c.dyn.Resource(metricsGVR).Namespace(c.namespace).Get(ctx, pod.GetName(), metav1.GetOptions{}); err == nil {
		containers, _, _ := unstructured.NestedSlice(m.Object, "containers")
		for _, ct := range containers {
			cm, _ := ct.(map[string]any)
			usage, _ := cm["usage"].(map[string]any)
			if q, err := resource.ParseQuantity(fmt.Sprint(usage["cpu"])); err == nil {
				cpu += int(q.MilliValue())
			}
			if q, err := resource.ParseQuantity(fmt.Sprint(usage["memory"])); err == nil {
				mem += int(q.Value() / (1 << 20))
			}
		}
	}
	return pod.GetName(), node, cpu, mem, nil
}

var (
	nodeGVR    = schema.GroupVersionResource{Version: "v1", Resource: "nodes"}
	runtimeGVR = schema.GroupVersionResource{Group: "node.k8s.io", Version: "v1", Resource: "runtimeclasses"}
)

// Cluster reports the server version, node count and runtime classes.
func (c *Client) Cluster(ctx context.Context) (string, int, []string, error) {
	v, err := c.disc.ServerVersion()
	if err != nil {
		return "", 0, nil, err
	}
	nodes, err := c.dyn.Resource(nodeGVR).List(ctx, metav1.ListOptions{})
	n := 0
	if err == nil {
		n = len(nodes.Items)
	}
	var rcs []string
	if list, err := c.dyn.Resource(runtimeGVR).List(ctx, metav1.ListOptions{}); err == nil {
		for _, rc := range list.Items {
			rcs = append(rcs, rc.GetName())
		}
	}
	return v.GitVersion, n, rcs, nil
}

var sandboxGVR = schema.GroupVersionResource{Group: "agents.x-k8s.io", Version: "v1beta1", Resource: "sandboxes"}

// SetPoolSize sets how many idle sandboxes the default warm pool keeps.
func (c *Client) SetPoolSize(ctx context.Context, n int) error {
	patch := []byte(fmt.Sprintf(`{"spec":{"replicas":%d}}`, n))
	_, err := c.dyn.Resource(poolGVR).Namespace(c.namespace).Patch(ctx, c.pool, types.MergePatchType, patch, metav1.PatchOptions{})
	return err
}

// Idle is a sandbox the warm pool holds for the next session.
type Idle struct {
	Name  string
	Image string
	Ready bool
}

// IdleSandboxes lists the sandboxes the default warm pool still owns (a
// claimed one belongs to its claim), with the image each was made from,
// and the image the pool's template now names.
func (c *Client) IdleSandboxes(ctx context.Context) ([]Idle, string, error) {
	pool, err := c.dyn.Resource(poolGVR).Namespace(c.namespace).Get(ctx, c.pool, metav1.GetOptions{})
	if err != nil {
		return nil, "", err
	}
	want := ""
	if ref, _, _ := unstructured.NestedString(pool.Object, "spec", "sandboxTemplateRef", "name"); ref != "" {
		if t, err := c.dyn.Resource(templateGVR).Namespace(c.namespace).Get(ctx, ref, metav1.GetOptions{}); err == nil {
			if cs, _, _ := unstructured.NestedSlice(t.Object, "spec", "podTemplate", "spec", "containers"); len(cs) > 0 {
				if m, ok := cs[0].(map[string]any); ok {
					want, _ = m["image"].(string)
				}
			}
		}
	}
	list, err := c.dyn.Resource(sandboxGVR).Namespace(c.namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, want, err
	}
	var out []Idle
	for _, sb := range list.Items {
		owned := false
		for _, o := range sb.GetOwnerReferences() {
			if o.Kind == "SandboxWarmPool" && o.UID == pool.GetUID() {
				owned = true
			}
		}
		if !owned || sb.GetDeletionTimestamp() != nil {
			continue
		}
		it := Idle{Name: sb.GetName()}
		if cs, _, _ := unstructured.NestedSlice(sb.Object, "spec", "podTemplate", "spec", "containers"); len(cs) > 0 {
			if m, ok := cs[0].(map[string]any); ok {
				it.Image, _ = m["image"].(string)
			}
		}
		conds, _, _ := unstructured.NestedSlice(sb.Object, "status", "conditions")
		for _, x := range conds {
			if m, _ := x.(map[string]any); m != nil && m["type"] == "Ready" && m["status"] == "True" {
				it.Ready = true
			}
		}
		out = append(out, it)
	}
	return out, want, nil
}

// DeleteSandbox deletes an idle sandbox; the pool makes a new one from its
// template.
func (c *Client) DeleteSandbox(ctx context.Context, name string) error {
	bg := metav1.DeletePropagationBackground
	err := c.dyn.Resource(sandboxGVR).Namespace(c.namespace).Delete(ctx, name, metav1.DeleteOptions{PropagationPolicy: &bg})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}
