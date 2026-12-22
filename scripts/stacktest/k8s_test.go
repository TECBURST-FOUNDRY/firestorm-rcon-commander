// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

//go:build stacktest

package stacktest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestKubernetes applies the postgres overlay on a throwaway kind cluster (its own kubeconfig file: no other cluster
// is ever touched), in a namespace with Pod Security "restricted", next to a throwaway PostgreSQL pod.
func TestKubernetes(t *testing.T) {
	need(t, "docker")
	need(t, "kind")
	need(t, "kubectl")
	root := repoRoot(t)
	rep := newReport(t, "Kubernetes overlay postgres on kind (Pod Security restricted)")
	img, tag := image(t, root)
	ref := img + ":" + tag

	tmp := t.TempDir()
	kubeconfig := filepath.Join(tmp, "kubeconfig")
	env := []string{"KUBECONFIG=" + kubeconfig}
	const cluster = "rcon-stacktest"
	kubectl := func(args ...string) (string, error) {
		return run(root, env, 6*time.Minute, "kubectl", append([]string{"--context", "kind-" + cluster}, args...)...)
	}
	const ns = "rcon-commander"

	rep.check("kind cluster created", func() (string, error) {
		if out, err := run(root, env, 8*time.Minute, "kind", "create", "cluster", "--name", cluster, "--kubeconfig", kubeconfig, "--wait", "180s"); err != nil {
			return "", fmt.Errorf("%w\n%s", err, out)
		}
		t.Cleanup(func() {
			if t.Failed() {
				out, _ := kubectl("-n", ns, "get", "pods,events", "-o", "wide")
				t.Logf("---- pods and events\n%s", out)
				out, _ = kubectl("-n", ns, "logs", "deploy/rcon-commander", "--tail", "80")
				t.Logf("---- commander log\n%s", out)
			}
			run(root, env, 3*time.Minute, "kind", "delete", "cluster", "--name", cluster, "--kubeconfig", kubeconfig)
		})
		out, _ := run(root, env, time.Minute, "kind", "version")
		return strings.TrimSpace(out), nil
	})

	rep.check("image loaded into the cluster", func() (string, error) {
		_, err := run(root, env, 5*time.Minute, "kind", "load", "docker-image", ref, "--name", cluster)
		return ref, err
	})

	pgPW, adminPW := randHex(16), randHex(12)
	secretFile := func(name, value string) string {
		p := filepath.Join(tmp, name)
		if err := os.WriteFile(p, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	rep.check("namespace with Pod Security restricted and the secrets", func() (string, error) {
		if _, err := kubectl("apply", "-f", "deploy/kubernetes/base/namespace.yaml"); err != nil {
			return "", err
		}
		mk := func(name, key, value string) error {
			_, err := kubectl("-n", ns, "create", "secret", "generic", name, "--from-file="+key+"="+secretFile(name, value))
			return err
		}
		url := fmt.Sprintf("postgres://rcon:%s@postgres:5432/rcon?sslmode=disable", pgPW)
		for _, s := range [][3]string{{"postgres-password", "password", pgPW}, {"rcon-commander-admin", "initial-admin-password", adminPW}, {"rcon-commander-database", "url", url}} {
			if err := mk(s[0], s[1], s[2]); err != nil {
				return "", err
			}
		}
		lbl, err := kubectl("get", "ns", ns, "-o", "jsonpath={.metadata.labels.pod-security\\.kubernetes\\.io/enforce}")
		if err != nil || lbl != "restricted" {
			return "", fmt.Errorf("enforce label: %q %v", lbl, err)
		}
		return "pod-security.kubernetes.io/enforce=restricted; 3 secrets made at run time", nil
	})

	rep.check("throwaway PostgreSQL pod ready", func() (string, error) {
		if _, err := kubectl("apply", "-f", "scripts/stacktest/k8s/postgres.yaml"); err != nil {
			return "", err
		}
		_, err := kubectl("-n", ns, "rollout", "status", "deploy/postgres", "--timeout=240s")
		return "admitted by restricted, ready", err
	})

	rep.check("overlay renders and applies", func() (string, error) {
		kdir := filepath.Join(tmp, "kust")
		if err := os.MkdirAll(kdir, 0o700); err != nil {
			t.Fatal(err)
		}
		overlayRel, err := filepath.Rel(kdir, filepath.Join(root, "deploy/kubernetes/overlays/postgres")) // kustomize refuses absolute paths
		if err != nil {
			t.Fatal(err)
		}
		// the image built from this checkout, loaded into the node: never pulled; no pull secret
		k := fmt.Sprintf(`apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - %s
images:
  - name: ghcr.io/tecburst-foundry/rcon-commander
    newName: %s
    newTag: %s
patches:
  - target: {kind: Deployment, name: rcon-commander}
    patch: |-
      - op: remove
        path: /spec/template/spec/imagePullSecrets
      - op: add
        path: /spec/template/spec/containers/0/imagePullPolicy
        value: Never
`, overlayRel, img, tag)
		if err := os.WriteFile(filepath.Join(kdir, "kustomization.yaml"), []byte(k), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := kubectl("kustomize", kdir)
		if err != nil {
			return "", err
		}
		rendered := filepath.Join(tmp, "rendered.yaml")
		if err := os.WriteFile(rendered, []byte(out), 0o600); err != nil {
			t.Fatal(err)
		}
		// the namespace exists already; the rest is applied as it is
		if _, err := kubectl("apply", "-f", rendered); err != nil {
			return "", err
		}
		return "kustomize build of deploy/kubernetes/overlays/postgres applied", nil
	})

	rep.check("commander pod ready under restricted, one replica", func() (string, error) {
		if _, err := kubectl("-n", ns, "rollout", "status", "deploy/rcon-commander", "--timeout=300s"); err != nil {
			return "", err
		}
		rep, err := kubectl("-n", ns, "get", "deploy/rcon-commander", "-o", "jsonpath={.spec.replicas} {.spec.template.spec.terminationGracePeriodSeconds}")
		if err != nil || strings.TrimSpace(rep) != "1 60" {
			return "", fmt.Errorf("replicas and grace period: %q %v", rep, err)
		}
		logs, _ := kubectl("-n", ns, "logs", "deploy/rcon-commander")
		if !strings.Contains(logs, "PostgreSQL") {
			return "", fmt.Errorf("the log does not say PostgreSQL:\n%s", tail(logs, 800))
		}
		return "ready, replicas 1, grace period 60 s, the log names PostgreSQL", nil
	})

	rep.check("/api/health and login through the Service", func() (string, error) {
		pf := exec.Command("kubectl", "--context", "kind-"+cluster, "-n", ns, "port-forward", "svc/rcon-commander", "18780:8780")
		pf.Env = append(os.Environ(), env...)
		if err := pf.Start(); err != nil {
			return "", err
		}
		defer func() { pf.Process.Kill(); pf.Wait() }()
		c := newClient(nil, "", "18780")
		base := "http://localhost:80"
		hdr := map[string]string{"Host": "localhost"}
		msg, ok := poll(60*time.Second, func() (bool, string) {
			r, err := c.do("GET", base+"/api/health", nil, hdr)
			if err != nil {
				return false, err.Error()
			}
			return r.status == 200, fmt.Sprintf("status %d", r.status)
		})
		if !ok {
			return "", fmt.Errorf("no health answer: %s", msg)
		}
		r, _ := c.do("POST", base+"/api/auth/login", map[string]string{"username": "admin", "password": adminPW}, hdr)
		if r.status != 204 {
			return "", fmt.Errorf("login as admin with the initial password: %d %s", r.status, r.body)
		}
		return "health 200 and admin login 204 on PostgreSQL", nil
	})
}
