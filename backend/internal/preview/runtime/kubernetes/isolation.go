package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
)

const (
	isolationTimeout = 90 * time.Second
	cleanupTimeout   = 30 * time.Second
	isolationPoll    = time.Second
)

// CheckIsolation creates "sl-<instance>-probe" with the task network
// policy and one pod that must see the Kubernetes API service refused and
// still reach kube-dns. The namespace is deleted whatever the result.
func (r *Runtime) CheckIsolation(ctx context.Context) (err error) {
	ctx, cancel := context.WithTimeout(ctx, isolationTimeout)
	defer cancel()

	api, err := r.apiAddress(ctx)
	if err != nil {
		return fmt.Errorf("isolation check: %w", err)
	}
	dns, err := r.serviceAddress(ctx, "kube-system", "kube-dns", "dns-tcp")
	if err != nil {
		return fmt.Errorf("isolation check: %w", err)
	}
	ns := "sl-" + r.set.Instance + "-" + runtime.ProbeTask
	// A probe namespace left by a killed runner must be gone first.
	if err := r.waitGone(ctx, ns); err != nil {
		return fmt.Errorf("isolation check: old probe namespace: %w", err)
	}
	defer func() {
		cctx, ccancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer ccancel()
		if _, derr := r.Delete(cctx, ns); derr != nil {
			err = errors.Join(err, fmt.Errorf("isolation check: cleanup: %w", derr))
		}
	}()

	base := labelsFor(r.set.Instance, runtime.ProbeTask)
	if _, err := r.c.CoreV1().Namespaces().Apply(ctx, namespaceAC(ns, base), applyOpts()); err != nil {
		return fmt.Errorf("isolation check: apply namespace: %w", err)
	}
	if err := r.bind(ctx, ns, base); err != nil {
		return fmt.Errorf("isolation check: %w", err)
	}
	if err := untilBound(ctx, func() error {
		_, err := r.c.NetworkingV1().NetworkPolicies(ns).Apply(ctx, networkPolicyAC(ns, base, r.set), applyOpts())
		return err
	}); err != nil {
		return fmt.Errorf("isolation check: apply network policy: %w", err)
	}
	pod, err := fromAC[corev1.Pod](probePodAC(ns, base, r.set.HelperImage, api, dns))
	if err != nil {
		return fmt.Errorf("isolation check: %w", err)
	}
	// Created, not applied: the runner's role may create pods but not patch them.
	if _, err := r.c.CoreV1().Pods(ns).Create(ctx, pod, metav1.CreateOptions{FieldManager: fieldManager}); err != nil {
		return fmt.Errorf("isolation check: create probe pod: %w", err)
	}

	t := time.NewTicker(isolationPoll)
	defer t.Stop()
	for {
		p, err := r.c.CoreV1().Pods(ns).Get(ctx, pod.Name, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("isolation check: get probe pod: %w", err)
		}
		switch p.Status.Phase {
		case corev1.PodSucceeded:
			return nil
		case corev1.PodFailed:
			return fmt.Errorf("isolation check failed: %s", probeFailure(p, api))
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("isolation check timed out with the probe pod %s: %w", pendingReason(p), ctx.Err())
		case <-t.C:
		}
	}
}

func probeFailure(p *corev1.Pod, api hostPort) string {
	for _, c := range p.Status.ContainerStatuses {
		if t := c.State.Terminated; t != nil {
			switch t.ExitCode {
			case 1:
				return fmt.Sprintf("network rules are not enforced, a pod reached the Kubernetes API at %s:%d", api.Host, api.Port)
			case 2:
				return "the probe could not reach kube-dns, so blocking cannot be proven: " + short(lastLine(t.Message))
			}
			return terminated(t)
		}
	}
	return "probe pod failed: " + short(p.Status.Message)
}

func pendingReason(p *corev1.Pod) string {
	for _, c := range p.Status.ContainerStatuses {
		if w := c.State.Waiting; w != nil && w.Reason != "" {
			return "waiting: " + w.Reason
		}
	}
	return "in phase " + string(p.Status.Phase)
}

// waitGone deletes the namespace if it exists and waits until it is gone.
func (r *Runtime) waitGone(ctx context.Context, ns string) error {
	t := time.NewTicker(isolationPoll)
	defer t.Stop()
	for {
		gone, err := r.Delete(ctx, ns)
		if err != nil || gone {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("namespace %s still deleting: %w", ns, ctx.Err())
		case <-t.C:
		}
	}
}

// fromAC turns an apply configuration into the typed object for Create, so
// objects made with Create (the probe pod, Jobs) share the hardening code
// of the applied ones.
func fromAC[T any](ac any) (*T, error) {
	b, err := json.Marshal(ac)
	if err != nil {
		return nil, fmt.Errorf("encode %T: %w", ac, err)
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("decode %T: %w", out, err)
	}
	return &out, nil
}
