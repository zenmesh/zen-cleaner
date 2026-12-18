// Copyright 2026 Zen Mesh. All rights reserved.

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	metadata "k8s.io/client-go/metadata"

	"github.com/zenmesh/zen-cleaner/internal/scan"
)

// ---- the deterministic metadata stub ---------------------------------------
//
// The upstream metadata fake panics on List in client-go 0.37; this stub
// implements exactly what the scan engine reads: namespaced Get/List
// over the seeded PartialObjectMetadata objects. It also pins the
// read-only law at the fake level: Delete/Patch refuse.

type stubMetadata struct {
	byGVR map[schema.GroupVersionResource][]*metav1.PartialObjectMetadata
}

func (m *stubMetadata) Resource(gvr schema.GroupVersionResource) metadata.Getter {
	return &stubMetaGetter{m: m, gvr: gvr}
}

type stubMetaGetter struct {
	m   *stubMetadata
	gvr schema.GroupVersionResource
	ns  string
}

func (g *stubMetaGetter) Namespace(ns string) metadata.ResourceInterface {
	g2 := *g
	g2.ns = ns
	return &g2
}

// the Getter IS the resource interface: the zero ns means cluster-scoped
// lookups (Get by name), a set ns scopes List/Get to the namespace.
func (g *stubMetaGetter) Get(ctx context.Context, name string, opts metav1.GetOptions, subs ...string) (*metav1.PartialObjectMetadata, error) {
	for _, o := range g.m.byGVR[g.gvr] {
		if o.Name == name && (g.ns == "" || o.Namespace == g.ns) {
			return o, nil
		}
	}
	return nil, fmt.Errorf("%s %q not found", g.gvr.Resource, name)
}

func (g *stubMetaGetter) List(ctx context.Context, opts metav1.ListOptions) (*metav1.PartialObjectMetadataList, error) {
	out := &metav1.PartialObjectMetadataList{}
	for _, o := range g.m.byGVR[g.gvr] {
		if g.ns == "" || o.Namespace == g.ns {
			cp := *o
			out.Items = append(out.Items, cp)
		}
	}
	return out, nil
}

func (g *stubMetaGetter) Delete(ctx context.Context, name string, options metav1.DeleteOptions, subs ...string) error {
	return fmt.Errorf("the read-only law: no delete path exists in the scan surface")
}

func (g *stubMetaGetter) DeleteCollection(ctx context.Context, options metav1.DeleteOptions, listOptions metav1.ListOptions) error {
	return fmt.Errorf("the read-only law: no delete path exists in the scan surface")
}

func (g *stubMetaGetter) Watch(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
	return nil, fmt.Errorf("watch is not part of the scan surface")
}

func (g *stubMetaGetter) Patch(ctx context.Context, name string, pt types.PatchType, data []byte, options metav1.PatchOptions, subs ...string) (*metav1.PartialObjectMetadata, error) {
	return nil, fmt.Errorf("the read-only law: no patch path exists in the scan surface")
}

func (g *stubMetaGetter) ResourceInterface() metadata.ResourceInterface { return g }

// ---- the fixture ------------------------------------------------------------

func agedMeta(ns, name string, age time.Duration, labels map[string]string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Namespace:         ns,
		Name:              name,
		CreationTimestamp: metav1.NewTime(time.Now().UTC().Add(-age)),
		Labels:            labels,
	}
}

// fakeCluster builds the two clients: the typed fake over the status
// kinds (battle-tested upstream fake) and the deterministic metadata
// stub over the ConfigMap/Secret metadata.
func fakeCluster(t *testing.T, typedObjs []runtime.Object, cms, secs []*metav1.PartialObjectMetadata) *scan.Clients {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := batchv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	typed := k8sfake.NewSimpleClientset(typedObjs...)
	meta := &stubMetadata{byGVR: map[schema.GroupVersionResource][]*metav1.PartialObjectMetadata{
		{Group: "", Version: "v1", Resource: "configmaps"}: cms,
		{Group: "", Version: "v1", Resource: "secrets"}:    secs,
	}}
	return &scan.Clients{
		Typed:    typed,
		Metadata: meta,
		Context:  "test-fixture",
	}
}

// ---- the handler suite ------------------------------------------------------

func TestScanToolOverFakeCluster(t *testing.T) {
	old := 48 * time.Hour

	pod := &corev1.Pod{ObjectMeta: agedMeta("ns1", "done-pod", old, nil), Status: corev1.PodStatus{Phase: corev1.PodSucceeded}}
	podRef := &corev1.Pod{ObjectMeta: agedMeta("ns1", "keeper-pod", old, nil), Spec: corev1.PodSpec{
		Containers: []corev1.Container{{Name: "c", EnvFrom: []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "cm-keep"}}}}}},
	}}
	cmUnref := &metav1.PartialObjectMetadata{ObjectMeta: agedMeta("ns1", "cm-unref", old, nil)}
	cmKeep := &metav1.PartialObjectMetadata{ObjectMeta: agedMeta("ns1", "cm-keep", old, nil)}
	secUnref := &metav1.PartialObjectMetadata{ObjectMeta: agedMeta("ns1", "sec-unref", old, nil)}

	clients := fakeCluster(t,
		[]runtime.Object{pod, podRef},
		[]*metav1.PartialObjectMetadata{cmUnref, cmKeep},
		[]*metav1.PartialObjectMetadata{secUnref},
	)
	srv := newScanWithClients(clients, ScanOptions{})

	// the scan tool: the versioned JSON with the right verdicts
	text, callErr := srv.Call("scan", []byte(`{"namespace":"ns1","older_than":"1h","recipes":["dead-pods","unreferenced-configmaps","unreferenced-secrets"]}`))
	if callErr != nil {
		t.Fatalf("scan tool error: %+v", callErr)
	}
	if !strings.Contains(text, `"schema": "zen-cleaner.scan/v1"`) {
		t.Fatalf("the scan tool result must carry the versioned schema:\n%s", text[:300])
	}
	if !strings.Contains(text, `"name": "done-pod"`) || !strings.Contains(text, `"name": "cm-unref"`) || !strings.Contains(text, `"name": "sec-unref"`) {
		t.Fatalf("the seeded candidates must appear:\n%s", text)
	}
	if strings.Contains(text, `"name": "cm-keep"`) {
		t.Fatalf("the referenced configmap must NOT be a candidate:\n%s", text)
	}

	// the explain tool: three honest answers (candidate / referenced
	// keeper / missing)
	explain := func(name string) map[string]any {
		text, callErr := srv.Call("explain_candidate", []byte(`{"kind":"ConfigMap","namespace":"ns1","name":"`+name+`","recipe":"unreferenced-configmaps","older_than":"1h"}`))
		if callErr != nil {
			t.Fatalf("explain %s: %+v", name, callErr)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(text), &m); err != nil {
			t.Fatalf("explain %s not JSON: %v", name, err)
		}
		return m
	}
	cand := explain("cm-unref")
	if cand["grade"] != "review" || cand["referencedInNamespace"] != false {
		t.Fatalf("the unreferenced candidate fact sheet wrong: %v", cand)
	}
	keep := explain("cm-keep")
	if keep["referencedInNamespace"] != true || keep["grade"] != "not-a-candidate" {
		t.Fatalf("the referenced keeper fact sheet wrong: %v", keep)
	}
	ghost := explain("cm-ghost")
	if ghost["exists"] != false {
		t.Fatalf("the missing object must be an honest exists=false: %v", ghost)
	}

	// the emit tool: dryRun unconditional
	emitText, callErr := srv.Call("emit_policy", []byte(`{"namespace":"ns1","older_than":"1h"}`))
	if callErr != nil {
		t.Fatalf("emit tool error: %+v", callErr)
	}
	if !strings.Contains(emitText, "dryRun: true") {
		t.Fatalf("the emitted policy must carry dryRun: true:\n%s", emitText)
	}

	// the structured usage errors
	if _, callErr := srv.Call("scan", []byte(`{"older_than":"nope"}`)); callErr == nil || callErr.Code != -32000 {
		t.Fatalf("the usage error must carry the usage code: %+v", callErr)
	}
	if _, callErr := srv.Call("does_not_exist", []byte("{}")); callErr == nil || callErr.Code == 0 {
		t.Fatalf("an unknown tool must be a structured error: %+v", callErr)
	}
}
