package main

import (
	"fmt"

	k8s "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime/kubernetes"
)

// newKube returns a builder of the Kubernetes runtime for an instance. With
// KUBECONFIG it uses that file, otherwise the pod's in-cluster config.
func newKube(s settings) (func(instance string) (runtime.Runtime, error), error) {
	var (
		cfg *rest.Config
		err error
	)
	if s.kubeconfig != "" {
		cfg, err = clientcmd.BuildConfigFromFlags("", s.kubeconfig)
	} else {
		cfg, err = rest.InClusterConfig()
	}
	if err != nil {
		return nil, fmt.Errorf("kubernetes config: %w", err)
	}
	cfg.UserAgent = "shiplog-runner/" + version
	client, err := k8s.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("kubernetes client: %w", err)
	}
	return func(instance string) (runtime.Runtime, error) {
		return kubernetes.New(client, kubernetes.Settings{
			Instance:        instance,
			RunnerNamespace: s.namespace,
			CodePort:        s.codePort,
			Defaults:        runtime.Limits{MemoryMiB: s.taskMemoryMiB, CPUMilli: s.taskCPUMilli},
			RESTConfig:      cfg,
			ToolImage:       s.defaultImage,
			DataNamespace:   s.dataNamespace,
			GatewayPort:     s.gatewayPort,
			StorageClass:    s.storageClass,
		})
	}, nil
}
