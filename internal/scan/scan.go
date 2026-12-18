// Copyright 2026 Zen Mesh. All rights reserved.

package scan

import (
	"context"
	"encoding/base64"
	"fmt"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Options is one scan invocation (the three surfaces translate their argv
// into exactly this struct — identical behavior by construction).
type Options struct {
	AllNamespaces bool
	Namespace     string // honored when !AllNamespaces; "" = kubeconfig default
	Kubeconfig    string // explicit --kubeconfig path ("" = standard rules)
	Context       string // --context override
	Recipes       []RecipeName
	OlderThan     time.Duration // the shared age law (default 24h)
	Output        string        // table | json | yaml
	Limit         int64         // per-List page size (never one unbounded list)
	MaxObjects    int64         // total-object cap; scan truncates honestly past it
	ContinueToken string        // resume a truncated scan
}

// ScanResult carries the rendered report plus the exit-code facts.
// LabelsForEmit is the in-memory side table (key ns/Kind/name -> labels)
// the emit bridge reads to build exact shared-label selectors; it is
// deliberately NOT part of the JSON report.
type ScanResult struct {
	Report        Report
	Candidate     bool // at least one candidate exists (drives --fail-on-candidates)
	LabelsForEmit map[string]map[string]string
}

// paginationToken is the composite resume token: base64("kind|namespace|continuation").
type paginationToken struct {
	Kind      string
	Namespace string
	Continue  string
}

func encodePageToken(t paginationToken) string {
	raw := t.Kind + "|" + t.Namespace + "|" + t.Continue
	return base64.StdEncoding.EncodeToString([]byte(raw))
}

func decodePageToken(s string) (paginationToken, error) {
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return paginationToken{}, fmt.Errorf("invalid continue token: %w", err)
	}
	parts := strings.SplitN(string(raw), "|", 3)
	if len(parts) != 3 {
		return paginationToken{}, fmt.Errorf("invalid continue token shape")
	}
	return paginationToken{Kind: parts[0], Namespace: parts[1], Continue: parts[2]}, nil
}

// Run executes the scan (read-only) and returns the report. Hard
// failures return an error whose wrapping states the exit-code class
// (exitUsage/exitTransport/exitRemote — see cmd/zen-cleaner/scan.go).
func Run(ctx context.Context, opts Options) (*ScanResult, error) {
	clients, err := NewClients(opts.Kubeconfig, opts.Context)
	if err != nil {
		return nil, &TransportError{cause: err}
	}
	return RunWithClients(ctx, clients, opts)
}

// RunWithClients is Run over the injected clients (the MCP server
// constructs its clients once at startup; the tests inject fakes — the
// engine logic is identical for both).
func RunWithClients(ctx context.Context, clients *Clients, opts Options) (*ScanResult, error) {
	now := time.Now().UTC()

	namespaces, scope, err := resolveScope(ctx, clients, opts)
	if err != nil {
		return nil, err
	}

	labelsForEmit := map[string]map[string]string{}
	report := Report{
		Schema:         SchemaV1,
		GeneratedAt:    now.Format(time.RFC3339),
		Context:        clients.Context,
		NamespaceScope: scope,
		OlderThan:      opts.OlderThan.String(),
		Recipes:        recipesAsStrings(opts.Recipes),
		Candidates:     []Candidate{},
		Excluded:       []Excluded{},
		Skipped:        []Skipped{},
	}

	// resume: a continue token narrows the scan to its (kind, ns) tail
	resume := paginationToken{}
	truncatedFromToken := false
	if opts.ContinueToken != "" {
		resume, err = decodePageToken(opts.ContinueToken)
		if err != nil {
			return nil, &UsageError{msg: err.Error()}
		}
		truncatedFromToken = true
	}

	scannedObjects := int64(0)
	seenNamespaces := map[string]bool{}

	// the kind probes, in a deterministic order
	kindOrder := probedKinds(opts.Recipes)
	for _, ns := range namespaces {
		// the reference sets are per-namespace (unreferenced-* recipes)
		refs, refErrs := buildReferenceSet(ctx, clients, ns)
		report.Skipped = append(report.Skipped, refErrs...)

		for _, kind := range kindOrder {
			if truncatedFromToken {
				// a resumed scan replays ONLY its recorded tail
				if kind != resume.Kind || ns != resume.Namespace {
					continue
				}
				truncatedFromToken = false // the tail runs once
			}
			seenNamespaces[ns] = true
			probes := recipesForKind(opts.Recipes, kind)
			if len(probes) == 0 {
				continue
			}
			cont := ""
			if resume.Kind == kind && resume.Namespace == ns && resume.Continue != "" {
				cont = resume.Continue
			}
			truncated, err := scanKindPages(ctx, clients, kind, ns, opts, probes, refs, now, cont, &pageState{
				scanned:  &scannedObjects,
				labels:   labelsForEmit,
				cands:    &report.Candidates,
				excluded: &report.Excluded,
				skipped:  &report.Skipped,
			})
			if err != nil {
				return nil, err
			}
			if truncated != "" {
				report.Truncated = true
				report.ContinueToken = truncated
				break
			}
		}
		if report.Truncated {
			// record the namespaces the truncated scan never reached
			break
		}
	}

	sortReport(&report)
	report.Summary = summarize(report, scannedObjects, seenNamespaces, namespaces, opts.AllNamespaces)
	return &ScanResult{
		Report:        report,
		Candidate:     report.Summary.TotalCandidates > 0,
		LabelsForEmit: labelsForEmit,
	}, nil
}

// resolveScope decides the namespace set the scan observes and the human
// scope label the report carries.
func resolveScope(ctx context.Context, clients *Clients, opts Options) ([]string, string, error) {
	if opts.AllNamespaces {
		namespaces, err := clients.NamespaceList(ctx)
		if err != nil {
			return nil, "", &RemoteError{cause: fmt.Errorf("list namespaces: %w", err)}
		}
		return namespaces, "all namespaces", nil
	}
	ns := opts.Namespace
	if ns == "" {
		ns = clients.CurrentNamespace(opts.Kubeconfig, opts.Context)
	}
	if ns == "" {
		return nil, "", &UsageError{msg: "no namespace: the kubeconfig context binds none — pass -n <ns> or -A"}
	}
	if opts.Namespace == "" {
		return []string{ns}, ns + " (the kubeconfig context's default namespace — pass -n or -A to widen)", nil
	}
	return []string{ns}, ns, nil
}

// pageState threads the scan accumulators through the page loop (the
// alternative — a closure web — reads worse at this size).
type pageState struct {
	scanned  *int64
	labels   map[string]map[string]string
	cands    *[]Candidate
	excluded *[]Excluded
	skipped  *[]Skipped
}

// scanKindPages lists one (kind, namespace) through its pages, feeding
// the accumulators. Returns a resume token when the max-objects cap
// truncated the scan mid-kind, "" when the kind completed. Non-Forbidden
// API failures propagate as RemoteError (never masked).
func scanKindPages(ctx context.Context, clients *Clients, kind, ns string, opts Options, probes []RecipeName, refs *ReferenceSet, now time.Time, cont string, st *pageState) (string, error) {
	for {
		if *st.scanned >= opts.MaxObjects {
			return encodePageToken(paginationToken{Kind: kind, Namespace: ns, Continue: cont}), nil
		}
		page := opts.Limit
		if page <= 0 {
			page = 500
		}
		if remaining := opts.MaxObjects - *st.scanned; page > remaining {
			page = remaining
		}
		batch, fetchedCont, err := listKind(ctx, clients, kind, ns, metav1.ListOptions{Limit: page, Continue: cont})
		if err != nil {
			if apierrors.IsForbidden(err) {
				*st.skipped = append(*st.skipped, Skipped{Namespace: ns, Kind: kind, Reason: "no permission (Forbidden) — absence of data is not zero"})
				return "", nil
			}
			return "", &RemoteError{cause: fmt.Errorf("list %s/%s: %w", strings.ToLower(kind)+"s", ns, err)}
		}
		cont = fetchedCont
		*st.scanned += int64(len(batch.items))
		for _, obj := range batch.items {
			st.labels[labelKeyOf(obj.GetNamespace(), kind, obj.GetName())] = obj.GetLabels()
		}
		cands, excl := evaluate(kind, batch, probes, refs, opts.OlderThan, now)
		*st.cands = append(*st.cands, cands...)
		*st.excluded = append(*st.excluded, excl...)
		if cont == "" {
			return "", nil
		}
	}
}

// metadataBatch is one page of one kind, already in the right shape.
type metadataBatch struct {
	items []metav1.Object
	// typed views (nil for the metadata-only kinds — ConfigMap/Secret
	// NEVER carry one: their values must not cross the wire)
	pods *corev1.PodList
	jobs *batchv1.JobList
	rss  *appsv1.ReplicaSetList
}

// listKind lists one (kind, namespace) page through the RIGHT client:
// Secret/ConfigMap ride the metadata client (values never received);
// Pod/Job/ReplicaSet use the typed client (status/spec the recipes need).
func listKind(ctx context.Context, c *Clients, kind, ns string, opts metav1.ListOptions) (metadataBatch, string, error) {
	switch kind {
	case "Secret":
		l, err := c.Metadata.Resource(schema.GroupVersionResource{Group: "", Version: "v1", Resource: "secrets"}).Namespace(ns).List(ctx, opts)
		if err != nil {
			return metadataBatch{}, "", err
		}
		items := make([]metav1.Object, 0, len(l.Items))
		for i := range l.Items {
			items = append(items, &l.Items[i])
		}
		return metadataBatch{items: items}, l.GetContinue(), nil
	case "ConfigMap":
		l, err := c.Metadata.Resource(schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}).Namespace(ns).List(ctx, opts)
		if err != nil {
			return metadataBatch{}, "", err
		}
		items := make([]metav1.Object, 0, len(l.Items))
		for i := range l.Items {
			items = append(items, &l.Items[i])
		}
		return metadataBatch{items: items}, l.GetContinue(), nil
	case "Pod":
		l, err := c.Typed.CoreV1().Pods(ns).List(ctx, opts)
		if err != nil {
			return metadataBatch{}, "", err
		}
		items := make([]metav1.Object, 0, len(l.Items))
		for i := range l.Items {
			items = append(items, &l.Items[i])
		}
		return metadataBatch{items: items, pods: l}, l.GetContinue(), nil
	case "Job":
		l, err := c.Typed.BatchV1().Jobs(ns).List(ctx, opts)
		if err != nil {
			return metadataBatch{}, "", err
		}
		items := make([]metav1.Object, 0, len(l.Items))
		for i := range l.Items {
			items = append(items, &l.Items[i])
		}
		return metadataBatch{items: items, jobs: l}, l.GetContinue(), nil
	case "ReplicaSet":
		l, err := c.Typed.AppsV1().ReplicaSets(ns).List(ctx, opts)
		if err != nil {
			return metadataBatch{}, "", err
		}
		items := make([]metav1.Object, 0, len(l.Items))
		for i := range l.Items {
			items = append(items, &l.Items[i])
		}
		return metadataBatch{items: items, rss: l}, l.GetContinue(), nil
	}
	return metadataBatch{}, "", &UsageError{msg: "kind " + kind + " is not a scan kind (the recipe vocabulary is closed)"}
}

// evaluate runs the kind's probes over one page.
func evaluate(kind string, batch metadataBatch, probes []RecipeName, refs *ReferenceSet, olderThan time.Duration, now time.Time) (candidates []Candidate, excluded []Excluded) {
	candidates = []Candidate{}
	excluded = []Excluded{}
	// The generic exclusion sweep covers the typed kinds only — the
	// metadata-only evaluators (evalUnreferencedMetadata/evalSecrets)
	// count their own exclusions, and double-counting the same object
	// would lie in the summary.
	genericSweep := kind != "ConfigMap" && kind != "Secret"
	if genericSweep {
		for _, obj := range batch.items {
			if reason := excludedReasonMeta(obj, kind); reason != "" {
				excluded = append(excluded, Excluded{Namespace: obj.GetNamespace(), Kind: kind, Name: obj.GetName(), Reason: reason})
			}
		}
	}
	switch kind {
	case "Pod":
		for _, c := range evalPods(batch.pods, olderThan, now) {
			if probesContains(probes, RecipeDeadPods) {
				candidates = append(candidates, c)
			}
		}
	case "Job":
		for _, recipe := range probes {
			if recipe == RecipeCompletedJobs || recipe == RecipeFailedJobs {
				candidates = append(candidates, evalJobs(batch.jobs, olderThan, now, recipe)...)
			}
		}
	case "ReplicaSet":
		if probesContains(probes, RecipeEmptyReplicaSets) {
			candidates = append(candidates, evalReplicaSets(batch.rss, olderThan, now)...)
		}
	case "ConfigMap":
		if probesContains(probes, RecipeUnreferencedConfigMaps) {
			c, e := evalUnreferencedMetadata("ConfigMap", batch.items, refs, olderThan, now, RecipeUnreferencedConfigMaps)
			candidates = append(candidates, c...)
			excluded = append(excluded, e...)
		}
	case "Secret":
		if probesContains(probes, RecipeUnreferencedSecrets) {
			c, e := evalSecrets(batch, refs, olderThan, now)
			candidates = append(candidates, c...)
			excluded = append(excluded, e...)
		}
	}
	return candidates, excluded
}

// evalSecrets adapts the metadata page into the unreferenced-secrets
// evaluation. The metadata-only guarantee means the typed Secret (its
// Type field) is never fetched: the ServiceAccount-token lifecycle is
// detected by the token-controller's annotation
// (kubernetes.io/service-account.name) that every created token carries.
func evalSecrets(batch metadataBatch, refs *ReferenceSet, olderThan time.Duration, now time.Time) ([]Candidate, []Excluded) {
	filtered := make([]metav1.Object, 0, len(batch.items))
	excluded := []Excluded{}
	for _, obj := range batch.items {
		ann := obj.GetAnnotations()
		if ann != nil && ann[corev1.ServiceAccountNameKey] != "" {
			excluded = append(excluded, Excluded{Namespace: obj.GetNamespace(), Kind: "Secret", Name: obj.GetName(), Reason: "ServiceAccount token (cluster-managed lifecycle)"})
			continue
		}
		filtered = append(filtered, obj)
	}
	cands, exc := evalUnreferencedMetadata("Secret", filtered, refs, olderThan, now, RecipeUnreferencedSecrets)
	return cands, append(excluded, exc...)
}

// buildReferenceSet reads the SAFE spec kinds (Pod/Ingress/ServiceAccount)
// in one namespace and returns the reference set plus honest skips.
func buildReferenceSet(ctx context.Context, c *Clients, ns string) (*ReferenceSet, []Skipped) {
	refs := NewReferenceSet()
	skips := []Skipped{}

	pods, err := c.Typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	switch {
	case err == nil:
		for i := range pods.Items {
			refs.AddPod(&pods.Items[i])
		}
	case apierrors.IsForbidden(err):
		skips = append(skips, Skipped{Namespace: ns, Kind: "Pod", Reason: "no permission (Forbidden) — unreferenced-* recipes are under-reported"})
	default:
		skips = append(skips, Skipped{Namespace: ns, Kind: "Pod", Reason: "unreadable (" + err.Error() + ") — unreferenced-* recipes are under-reported"})
	}

	ings, err := c.Typed.NetworkingV1().Ingresses(ns).List(ctx, metav1.ListOptions{})
	switch {
	case err == nil:
		for i := range ings.Items {
			refs.AddIngress(&ings.Items[i])
		}
	case apierrors.IsForbidden(err):
		skips = append(skips, Skipped{Namespace: ns, Kind: "Ingress", Reason: "no permission (Forbidden) — TLS secret references unverified"})
	default:
		skips = append(skips, Skipped{Namespace: ns, Kind: "Ingress", Reason: "unreadable — TLS secret references unverified"})
	}

	sas, err := c.Typed.CoreV1().ServiceAccounts(ns).List(ctx, metav1.ListOptions{})
	switch {
	case err == nil:
		for i := range sas.Items {
			refs.AddServiceAccount(&sas.Items[i])
		}
	case apierrors.IsForbidden(err):
		skips = append(skips, Skipped{Namespace: ns, Kind: "ServiceAccount", Reason: "no permission (Forbidden) — SA secret references unverified"})
	default:
		skips = append(skips, Skipped{Namespace: ns, Kind: "ServiceAccount", Reason: "unreadable — SA secret references unverified"})
	}
	return refs, skips
}

// ---- ordering + summary --------------------------------------------------

func sortReport(r *Report) {
	sort.SliceStable(r.Candidates, func(i, j int) bool {
		a, b := r.Candidates[i], r.Candidates[j]
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Name < b.Name
	})
	sort.SliceStable(r.Excluded, func(i, j int) bool {
		a, b := r.Excluded[i], r.Excluded[j]
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Name < b.Name
	})
	sort.SliceStable(r.Skipped, func(i, j int) bool {
		a, b := r.Skipped[i], r.Skipped[j]
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Kind < b.Kind
	})
	// dedupe skips (a reference-set failure and a probe can hit the same cell)
	seen := map[Skipped]bool{}
	out := r.Skipped[:0]
	for _, s := range r.Skipped {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	r.Skipped = out
}

func summarize(r Report, scannedObjects int64, seenNamespaces map[string]bool, requested []string, all bool) Summary {
	perRecipe := map[string]int{}
	for _, c := range r.Candidates {
		perRecipe[c.Recipe]++
	}
	nsCount := len(seenNamespaces)
	if all {
		nsCount = len(requested)
	}
	return Summary{
		TotalCandidates:   len(r.Candidates),
		PerRecipe:         perRecipe,
		Excluded:          len(r.Excluded),
		SkippedProbes:     len(r.Skipped),
		ScannedNamespaces: nsCount,
		ScannedObjects:    int(scannedObjects),
		Truncated:         r.Truncated,
	}
}

// labelKeyOf is the side-table key (ns/Kind/name).
func labelKeyOf(ns, kind, name string) string { return ns + "/" + kind + "/" + name }

// ---- small helpers --------------------------------------------------------

func recipesAsStrings(rs []RecipeName) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = string(r)
	}
	return out
}

func probesContains(ps []RecipeName, p RecipeName) bool {
	for _, x := range ps {
		if x == p {
			return true
		}
	}
	return false
}

// probedKinds returns the kinds the selected recipes probe, deterministically.
func probedKinds(rs []RecipeName) []string {
	set := map[string]bool{}
	for _, r := range rs {
		for _, k := range RecipeKinds[r] {
			set[k] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func recipesForKind(rs []RecipeName, kind string) []RecipeName {
	out := []RecipeName{}
	for _, r := range rs {
		for _, k := range RecipeKinds[r] {
			if k == kind {
				out = append(out, r)
				break
			}
		}
	}
	return out
}
