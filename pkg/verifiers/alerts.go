package verifiers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"
)

const (
	monitoringNamespace = "openshift-monitoring"
	// thanosQuerySelector matches the thanos-querier pods. The thanos-query
	// container serves the aggregated (platform + user-workload) Prometheus HTTP
	// API on 127.0.0.1:thanosQueryPort, in front of which kube-rbac-proxy exposes
	// the authenticated service ports.
	thanosQuerySelector = "app.kubernetes.io/name=thanos-query"
	thanosQueryPort     = 9090
	alertsPath          = "/api/v1/alerts"
)

// alertsResponse models the subset of the Prometheus/Thanos HTTP API
// (/api/v1/alerts) response that we care about.
type alertsResponse struct {
	Status string `json:"status"`
	Data   struct {
		Alerts []prometheusAlert `json:"alerts"`
	} `json:"data"`
	ErrorType string `json:"errorType"`
	Error     string `json:"error"`
}

type prometheusAlert struct {
	Labels map[string]string `json:"labels"`
	State  string            `json:"state"`
}

// defaultExcludedAlerts are alerts that are expected to be present on a healthy
// cluster and should not be treated as failures. Watchdog always fires by design
// (it proves the alerting pipeline is working).
var defaultExcludedAlerts = map[string]bool{
	"Watchdog": true,
}

// VerifyNoCriticalAlerts fails if any critical-severity alert is firing in the
// cluster's in-cluster monitoring stack. It is intended to run after cluster
// creation to catch pre-GA alert bugs.
//
// It reaches the Thanos Querier by port-forwarding to a thanos-querier pod
// through the Kubernetes API server and querying the thanos-query container's
// internal (127.0.0.1) HTTP port directly. This works for both public and
// private clusters: the API server is always reachable (unlike the public apps
// route), and the internal port sits in front of kube-rbac-proxy so no bearer
// token is required. The API-server service proxy is unusable here because it
// strips the Authorization header before forwarding, so kube-rbac-proxy rejects
// the request with 401.
//
// Alerts named in excludeAlerts (in addition to the built-in allowlist) are ignored.
func VerifyNoCriticalAlerts(ctx context.Context, kubeClient kubernetes.Interface, restConfig *rest.Config, excludeAlerts ...string) error {
	excluded := make(map[string]bool, len(defaultExcludedAlerts)+len(excludeAlerts))
	for name := range defaultExcludedAlerts {
		excluded[name] = true
	}
	for _, name := range excludeAlerts {
		excluded[strings.TrimSpace(name)] = true
	}

	alerts, err := fetchAlerts(ctx, kubeClient, restConfig)
	if err != nil {
		return err
	}

	var firing []string
	for _, alert := range alerts {
		if alert.State != "firing" {
			continue
		}
		if alert.Labels["severity"] != "critical" {
			continue
		}
		name := alert.Labels["alertname"]
		if excluded[name] {
			continue
		}
		detail := name
		if ns := alert.Labels["namespace"]; ns != "" {
			detail = fmt.Sprintf("%s (namespace=%s)", name, ns)
		}
		firing = append(firing, detail)
	}

	if len(firing) > 0 {
		sort.Strings(firing)
		return fmt.Errorf("critical alerts firing:\n  %s", strings.Join(firing, "\n  "))
	}

	return nil
}

// fetchAlerts port-forwards to a running thanos-querier pod and queries its
// internal alerts endpoint.
func fetchAlerts(ctx context.Context, kubeClient kubernetes.Interface, restConfig *rest.Config) ([]prometheusAlert, error) {
	podName, err := runningThanosQuerierPod(ctx, kubeClient)
	if err != nil {
		return nil, err
	}

	roundTripper, upgrader, err := spdy.RoundTripperFor(restConfig)
	if err != nil {
		return nil, fmt.Errorf("building port-forward transport: %w", err)
	}
	fwURL := kubeClient.CoreV1().RESTClient().Post().
		Resource("pods").
		Namespace(monitoringNamespace).
		Name(podName).
		SubResource("portforward").
		URL()
	dialer := spdy.NewDialer(upgrader, &http.Client{Transport: roundTripper}, http.MethodPost, fwURL)

	stopCh := make(chan struct{})
	readyCh := make(chan struct{})
	defer close(stopCh)

	// Local port 0 lets the OS pick a free port.
	fw, err := portforward.New(dialer, []string{fmt.Sprintf("0:%d", thanosQueryPort)}, stopCh, readyCh, io.Discard, io.Discard)
	if err != nil {
		return nil, fmt.Errorf("creating port-forward to %s: %w", podName, err)
	}

	errCh := make(chan error, 1)
	go func() { errCh <- fw.ForwardPorts() }()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case err := <-errCh:
		return nil, fmt.Errorf("port-forward to %s failed: %w", podName, err)
	case <-readyCh:
	}

	ports, err := fw.GetPorts()
	if err != nil {
		return nil, fmt.Errorf("getting forwarded port: %w", err)
	}
	localPort := ports[0].Local

	return queryAlerts(ctx, localPort)
}

// runningThanosQuerierPod returns the name of a running thanos-querier pod.
func runningThanosQuerierPod(ctx context.Context, kubeClient kubernetes.Interface) (string, error) {
	pods, err := kubeClient.CoreV1().Pods(monitoringNamespace).List(ctx, metav1.ListOptions{
		LabelSelector: thanosQuerySelector,
	})
	if err != nil {
		return "", fmt.Errorf("listing thanos-querier pods: %w", err)
	}
	for _, pod := range pods.Items {
		if pod.Status.Phase == corev1.PodRunning {
			return pod.Name, nil
		}
	}
	return "", fmt.Errorf("no running thanos-querier pod found in %s (selector %q)", monitoringNamespace, thanosQuerySelector)
}

// queryAlerts fetches and parses the alerts endpoint on the forwarded local port.
func queryAlerts(ctx context.Context, localPort uint16) ([]prometheusAlert, error) {
	url := fmt.Sprintf("http://127.0.0.1:%d%s", localPort, alertsPath)
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("building alerts request: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("querying thanos-querier alerts: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading alerts response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("alerts query returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed alertsResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("parsing alerts response: %w", err)
	}
	if parsed.Status != "success" {
		return nil, fmt.Errorf("alerts query returned status %q: %s: %s", parsed.Status, parsed.ErrorType, parsed.Error)
	}
	return parsed.Data.Alerts, nil
}
