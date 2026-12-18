// Copyright 2026 Zen Mesh. All rights reserved.

package scan

import (
	"context"
	"fmt"
	"sort"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// Clients carries the two client planes scan uses:
//
//   - Metadata: the PARTIAL-OBJECT-METADATA client. ConfigMaps and Secrets
//     are listed EXCLUSIVELY through it, so their values never cross the
//     wire (law 2: not merely not printed — never received).
//   - Typed: the ordinary typed client for Pod/Job/ReplicaSet (the recipes
//     need status/spec fields those metadata cannot carry — phases,
//     terminal conditions, replica counts) plus namespace/SERVICEACCOUNT/
//     Ingress reads that build the reference sets. None of these kinds
//     carry Secret material.
//
// argv[0] plays no role anywhere in this package: the three invocation
// surfaces (zen cleaner scan / zen-cleaner scan / kubectl zen-cleaner scan)
// run identical code.
type Clients struct {
	Metadata metadata.Interface
	Typed    kubernetes.Interface
	Context  string
}

// NewClients resolves the kubeconfig (explicit path or the standard
// loading rules) and the optional context override, and builds both
// clients. No zen platform context is required (scan talks to the
// cluster the operator's own kubeconfig names).
func NewClients(kubeconfigPath, contextOverride string) (*Clients, error) {
	var loadingRules *clientcmd.ClientConfigLoadingRules
	if kubeconfigPath != "" {
		loadingRules = &clientcmd.ClientConfigLoadingRules{ExplicitPath: kubeconfigPath}
	} else {
		loadingRules = clientcmd.NewDefaultClientConfigLoadingRules() // KUBECONFIG env + ~/.kube/config precedence
	}
	overrides := &clientcmd.ConfigOverrides{}
	if contextOverride != "" {
		overrides.CurrentContext = contextOverride
	}
	cfg := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loadingRules, overrides)
	restCfg, err := cfg.ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("kubeconfig: %w", err)
	}
	// the context name for the report (identity only — never a server URL)
	ctxName := contextOverride
	if ctxName == "" {
		if raw, err := cfg.RawConfig(); err == nil {
			ctxName = raw.CurrentContext
		}
	}
	metaCfg := rest.CopyConfig(restCfg)
	metaClient, err := metadata.NewForConfig(metaCfg)
	if err != nil {
		return nil, fmt.Errorf("metadata client: %w", err)
	}
	typedClient, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("typed client: %w", err)
	}
	return &Clients{Metadata: metaClient, Typed: typedClient, Context: ctxName}, nil
}

// CurrentNamespace resolves the namespace the kubeconfig context binds
// (used when neither -A nor -n is given; the report says which).
func (c *Clients) CurrentNamespace(kubeconfigPath, contextOverride string) string {
	var loadingRules *clientcmd.ClientConfigLoadingRules
	if kubeconfigPath != "" {
		loadingRules = &clientcmd.ClientConfigLoadingRules{ExplicitPath: kubeconfigPath}
	} else {
		loadingRules = clientcmd.NewDefaultClientConfigLoadingRules()
	}
	raw, err := loadingRules.Load()
	if err != nil {
		return ""
	}
	name := contextOverride
	if name == "" {
		name = raw.CurrentContext
	}
	if ctx, ok := raw.Contexts[name]; ok && ctx != nil {
		return ctx.Namespace
	}
	return ""
}

// NamespaceList returns every namespace the operator can see. The error
// is the caller's skip signal (an operator without namespace list cannot
// run -A — reported, never silently narrowed).
func (c *Clients) NamespaceList(ctx context.Context) ([]string, error) {
	ns, err := c.Typed.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ns.Items))
	for i := range ns.Items {
		out = append(out, ns.Items[i].Name)
	}
	sort.Strings(out)
	return out, nil
}
