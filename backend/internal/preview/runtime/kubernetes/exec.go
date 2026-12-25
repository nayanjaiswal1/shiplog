package kubernetes

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
	utilexec "k8s.io/client-go/util/exec"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
)

// ErrNoPod means the service has no running pod to exec in.
var ErrNoPod = errors.New("kubernetes runtime: service has no running pod")

// Exec implements runtime.Runtime: it runs e.Command in the "app" container
// of the service's running pod, over WebSocket with SPDY as the fallback.
// The runner's task role needs pods/exec create (and get, for WebSocket).
func (r *Runtime) Exec(ctx context.Context, namespace, service string, e runtime.Exec) (int, error) {
	if r.set.RESTConfig == nil {
		return -1, errors.New("kubernetes runtime: exec needs Settings.RESTConfig")
	}
	if len(e.Command) == 0 || e.Stdout == nil || e.Stderr == nil {
		return -1, errors.New("kubernetes runtime: exec needs a command, stdout and stderr")
	}
	pods, err := r.c.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: labels.SelectorFromSet(map[string]string{runtime.LabelService: service}).String(),
	})
	if err != nil {
		return -1, fmt.Errorf("kubernetes runtime: list pods of %s: %w", service, err)
	}
	pod := ""
	for _, p := range pods.Items {
		if p.Status.Phase == corev1.PodRunning && p.DeletionTimestamp == nil {
			pod = p.Name
			break
		}
	}
	if pod == "" {
		return -1, ErrNoPod
	}
	req := r.c.CoreV1().RESTClient().Post().Resource("pods").Namespace(namespace).Name(pod).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: "app", Command: e.Command, Stdin: e.Stdin != nil, Stdout: true, Stderr: true,
		}, scheme.ParameterCodec)
	ws, err := remotecommand.NewWebSocketExecutor(r.set.RESTConfig, "GET", req.URL().String())
	if err != nil {
		return -1, fmt.Errorf("kubernetes runtime: exec: %w", err)
	}
	spdy, err := remotecommand.NewSPDYExecutor(r.set.RESTConfig, "POST", req.URL())
	if err != nil {
		return -1, fmt.Errorf("kubernetes runtime: exec: %w", err)
	}
	ex, err := remotecommand.NewFallbackExecutor(ws, spdy, func(err error) bool {
		return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
	})
	if err != nil {
		return -1, fmt.Errorf("kubernetes runtime: exec: %w", err)
	}
	err = ex.StreamWithContext(ctx, remotecommand.StreamOptions{Stdin: e.Stdin, Stdout: e.Stdout, Stderr: e.Stderr})
	var exit utilexec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &exit):
		return exit.ExitStatus(), nil
	default:
		return -1, fmt.Errorf("kubernetes runtime: exec in %s/%s: %w", namespace, pod, err)
	}
}
