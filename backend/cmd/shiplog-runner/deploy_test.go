package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The install files of the runner (deploy/runner, deploy/local, deploy/agent)
// read as data: least-privilege RBAC, the admission policy wired in and
// failing closed, the runner's own hardening, pinned images, loopback-only
// ports and a process limit for task pods (security §5.2 item 12). The
// cluster test (check-policy.sh, CI job cluster) proves the policy acts;
// this one catches an edit that loosens a file.

const deployDir = "../../../deploy/"

type obj = map[string]any

func docs(t *testing.T, file string) []obj {
	t.Helper()
	b, err := os.ReadFile(deployDir + file)
	if err != nil {
		t.Fatal(err)
	}
	var out []obj
	dec := yaml.NewDecoder(bytes.NewReader(b))
	for {
		var d obj
		if err := dec.Decode(&d); errors.Is(err, io.EOF) {
			return out
		} else if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if d != nil {
			out = append(out, d)
		}
	}
}

// at walks keys (string) and indexes (int); nil when a step is missing.
func at(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, _ := v.(obj)
			v = m[k]
		case int:
			l, _ := v.([]any)
			if k >= len(l) {
				return nil
			}
			v = l[k]
		}
	}
	return v
}

func strs(v any) []string {
	var out []string
	l, _ := v.([]any)
	for _, x := range l {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

func find(t *testing.T, ds []obj, kind, name string) obj {
	t.Helper()
	for _, d := range ds {
		if d["kind"] == kind && at(d, "metadata", "name") == name {
			return d
		}
	}
	t.Fatalf("no %s %s", kind, name)
	return nil
}

func TestDeployRBAC(t *testing.T) {
	ds := docs(t, "runner/rbac.yaml")
	resources := map[string][]string{} // ClusterRole name → resources
	for _, d := range ds {
		if d["kind"] == "ClusterRoleBinding" && at(d, "roleRef", "name") != "shiplog-runner" {
			t.Errorf("ClusterRoleBinding of %v: the task role is bound only per namespace", at(d, "roleRef", "name"))
		}
		rules, _ := d["rules"].([]any)
		for _, r := range rules {
			all := append(append(strs(at(r, "apiGroups")), strs(at(r, "resources"))...), strs(at(r, "verbs"))...)
			if slices.Contains(all, "*") {
				t.Errorf("%s %v: wildcard in %v", d["kind"], at(d, "metadata", "name"), r)
			}
			res := strs(at(r, "resources"))
			for _, banned := range []string{"configmaps", "persistentvolumes", "nodes", "clusterrolebindings", "serviceaccounts"} {
				if slices.Contains(res, banned) {
					t.Errorf("%v may touch %s", at(d, "metadata", "name"), banned)
				}
			}
			if slices.Contains(res, "secrets") && !slices.Equal(strs(at(r, "verbs")), []string{"create", "delete"}) {
				t.Errorf("secrets verbs %v: the runner never reads a secret back", strs(at(r, "verbs")))
			}
			if slices.Contains(res, "clusterroles") && !slices.Equal(strs(at(r, "resourceNames")), []string{"shiplog-runner-task"}) {
				t.Errorf("bind on clusterroles %v", at(r, "resourceNames"))
			}
			if d["kind"] == "Role" && len(strs(at(r, "resourceNames"))) == 0 {
				t.Errorf("Role in %v without resourceNames", at(d, "metadata", "namespace"))
			}
			if d["kind"] == "ClusterRole" {
				name := at(d, "metadata", "name").(string)
				resources[name] = append(resources[name], res...)
			}
		}
	}
	slices.Sort(resources["shiplog-runner"])
	if want := []string{"clusterroles", "namespaces", "rolebindings"}; !slices.Equal(resources["shiplog-runner"], want) {
		t.Errorf("cluster-wide resources %v, want %v", resources["shiplog-runner"], want)
	}

	pol := find(t, docs(t, "runner/admission.yaml"), "ValidatingAdmissionPolicy", "shiplog-runner")
	bind := find(t, docs(t, "runner/admission.yaml"), "ValidatingAdmissionPolicyBinding", "shiplog-runner")
	if at(pol, "spec", "failurePolicy") != "Fail" || !slices.Equal(strs(at(bind, "spec", "validationActions")), []string{"Deny"}) ||
		at(bind, "spec", "paramRef", "parameterNotFoundAction") != "Deny" {
		t.Error("the admission policy does not fail closed")
	}
	if res := strs(at(docs(t, "runner/kustomization.yaml")[0], "resources")); !slices.Contains(res, "admission.yaml") || !slices.Contains(res, "rbac.yaml") {
		t.Errorf("kustomization resources %v", res)
	}
}

func TestDeployRunnerHardened(t *testing.T) {
	d := find(t, docs(t, "runner/runner.yaml"), "Deployment", "shiplog-runner")
	p := at(d, "spec", "template", "spec")
	if at(p, "securityContext", "runAsNonRoot") != true || at(p, "securityContext", "seccompProfile", "type") != "RuntimeDefault" {
		t.Errorf("pod securityContext %v", at(p, "securityContext"))
	}
	for _, k := range []string{"hostNetwork", "hostPID", "hostIPC"} {
		if at(p, k) == true {
			t.Errorf("%s", k)
		}
	}
	for _, v := range at(p, "volumes").([]any) {
		if at(v, "hostPath") != nil {
			t.Errorf("hostPath volume %v", at(v, "name"))
		}
	}
	for _, c := range at(p, "containers").([]any) {
		sc := at(c, "securityContext")
		if at(sc, "allowPrivilegeEscalation") != false || at(sc, "readOnlyRootFilesystem") != true || at(sc, "privileged") == true ||
			!slices.Equal(strs(at(sc, "capabilities", "drop")), []string{"ALL"}) || at(sc, "capabilities", "add") != nil {
			t.Errorf("container %v securityContext %v", at(c, "name"), sc)
		}
		if at(c, "resources", "limits", "memory") == nil {
			t.Errorf("container %v has no memory limit", at(c, "name"))
		}
	}
	for _, f := range []string{"runner/kustomization.yaml", "local/runner/kustomization.yaml"} {
		for _, img := range at(docs(t, f)[0], "images").([]any) {
			if tag, _ := at(img, "newTag").(string); tag == "" || tag == "latest" {
				t.Errorf("%s: image %v not pinned to a tag", f, at(img, "name"))
			}
		}
	}
}

// pinnedImage: an explicit tag that is not latest (a ${VAR:-default} tag
// counts, as install.sh sets it).
var pinnedImage = regexp.MustCompile(`:[^/:]+$`)

func TestDeployLocalCompose(t *testing.T) {
	c := docs(t, "local/compose.yaml")[0]
	for name, s := range at(c, "services").(obj) {
		img, _ := at(s, "image").(string)
		if img == "" {
			img, _ = at(c, "x-backend", "image").(string)
		}
		if !pinnedImage.MatchString(img) || strings.HasSuffix(img, ":latest") {
			t.Errorf("%s: image %q not pinned", name, img)
		}
		ports, _ := at(s, "ports").([]any)
		for _, p := range ports {
			if ps, _ := p.(string); !strings.HasPrefix(ps, "127.0.0.1:") {
				t.Errorf("%s: port %v not bound to 127.0.0.1", name, p)
			}
		}
		if at(s, "privileged") == true && name != "k3s" {
			t.Errorf("%s is privileged", name)
		}
		if at(s, "network_mode") == "host" {
			t.Errorf("%s uses the host network", name)
		}
	}
	if !slices.ContainsFunc(strs(at(c, "services", "k3s", "command")), func(a string) bool {
		return strings.HasPrefix(a, "--kubelet-arg=pod-max-pids=")
	}) {
		t.Error("k3s sets no process limit per pod (pod-max-pids)")
	}
}

func TestDeployAgentImage(t *testing.T) {
	b, err := os.ReadFile(deployDir + "agent/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	users := regexp.MustCompile(`(?m)^USER\s+(\S+)`).FindAllStringSubmatch(string(b), -1)
	if len(users) == 0 || strings.HasPrefix(users[len(users)-1][1], "root") || strings.HasPrefix(users[len(users)-1][1], "0") {
		t.Errorf("the agent image does not end as a non-root user: %v", users)
	}
	for _, pkg := range regexp.MustCompile(`@(?:anthropic-ai|openai)/[a-z-]+(@\S+)?`).FindAllStringSubmatch(string(b), -1) {
		if pkg[1] == "" {
			t.Errorf("CLI %s not pinned to a version", pkg[0])
		}
	}
}
