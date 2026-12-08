//go:build E2Etests

package e2e

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/openshift-online/rosa-e2e/pkg/framework"
	"github.com/openshift-online/rosa-e2e/pkg/labels"
	"github.com/openshift-online/rosa-e2e/pkg/verifiers"
)

// PrivateLink row of the ROSAENG-308 provision x validate matrix (ROSAENG-63350).
//
// On HCP the PrivateLink posture is a private API endpoint plus a private
// default ingress (the pilot workflow provisions PRIVATE=true +
// PRIVATE_DEFAULT_INGRESS=true; on HCP the rosa CLI maps PrivateLink to those
// flags). The specs self-select via FEATURE_PRIVATE, exported from the
// feature_flags.private contract flag that rosa-e2e-rosa-cli-publish-contract
// records — other rows (public clusters) skip cleanly.
//
// The customer-plane spec asserts the property the generic tails cannot: the
// validation traffic in CI reaches a private cluster through the backplane,
// bypassing the private path entirely, so PrivateLink connectivity must be
// proven from inside the cluster. The platform-plane spec asserts the AVO
// VpcEndpoints (observed live on staging MCs as "private-hcp" per hosted
// cluster) are Available.

// skipUnlessPrivateCluster gates the suite on the contract flag recorded by
// the provisioner head (feature_flags.private, exported as FEATURE_PRIVATE).
func skipUnlessPrivateCluster() {
	if cfg.ClusterID == "" {
		Skip("CLUSTER_ID not set")
	}
	if os.Getenv("FEATURE_PRIVATE") != "true" {
		Skip("Cluster does not have a private API endpoint (feature_flags.private not set)")
	}
}

// ── Customer plane: private DNS and private reachability ───────────────────

var _ = Describe("PrivateLink: Connectivity",
	labels.Medium, labels.Positive, labels.HCP, labels.PrivateLink, labels.CustomerFeatures, labels.DataPlane, func() {
		BeforeEach(func() {
			skipUnlessPrivateCluster()
		})

		It("should reach the API server and the default ingress through private DNS", func(ctx context.Context) {
			tc := framework.NewTestContext(cfg, conn)

			By("Initializing hosted cluster clients")
			Expect(tc.InitHCClients()).To(Succeed())

			// The kubeconfig in use may reach the API through the backplane,
			// so the real API hostname comes from the OCM cluster record.
			By("Resolving the cluster's API URL from OCM")
			resp, err := tc.Connection().ClustersMgmt().V1().Clusters().Cluster(cfg.ClusterID).Get().SendContext(ctx)
			Expect(err).NotTo(HaveOccurred(), "getting cluster from OCM")
			apiURL := resp.Body().API().URL()
			Expect(apiURL).NotTo(BeEmpty(), "cluster has no API URL")
			parsed, err := url.Parse(apiURL)
			Expect(err).NotTo(HaveOccurred(), "parsing API URL %s", apiURL)
			apiHost := parsed.Hostname()
			Expect(apiHost).NotTo(BeEmpty(), "API URL %s has no hostname", apiURL)

			By("Reading the console route host from the cluster")
			routeGVR := schema.GroupVersionResource{
				Group:    "route.openshift.io",
				Version:  "v1",
				Resource: "routes",
			}
			consoleRoute, err := tc.HCDynamicClient().Resource(routeGVR).Namespace("openshift-console").
				Get(ctx, "console", metav1.GetOptions{})
			Expect(err).NotTo(HaveOccurred(), "getting the console route")
			consoleHost, found, err := unstructured.NestedString(consoleRoute.Object, "spec", "host")
			Expect(err).NotTo(HaveOccurred(), "reading the console route host")
			Expect(found && consoleHost != "").To(BeTrue(), "console route has no host")

			// A pod in the cluster resolves both hostnames through the VPC's
			// private DNS and reaches them through the private API endpoint
			// and the private default ingress — the path CI traffic never
			// takes, because the validation tail uses the backplane.
			namespace := "e2e-privatelink-probe"
			By("Creating probe namespace " + namespace)
			cleanup, err := framework.CreateTestNamespace(ctx, tc.HCKubeClient(), namespace)
			if cleanup != nil {
				DeferCleanup(cleanup)
			}
			Expect(err).NotTo(HaveOccurred(), "creating probe namespace")

			By("Running the private-connectivity probe pod")
			podName := "privatelink-probe"
			// Every emitted line must be a single line: the Go side parses the
			// probe output line by line. getent ahosts enumerates the complete
			// address list (musl's getent hosts prints only the first address,
			// which could hide a public record behind a private one); it
			// repeats each address per socket type, so the addresses are
			// deduplicated. The /version response is indented JSON with
			// internal newlines, so it is flattened.
			probe := fmt.Sprintf(`
set -e
echo "API_DNS: $(getent ahosts %s | awk '{print $1}' | sort -u | tr '\n' ' ')"
echo "CONSOLE_DNS: $(getent ahosts %s | awk '{print $1}' | sort -u | tr '\n' ' ')"
echo "API_HTTP: $(curl -sk --max-time 30 https://%s/version | tr '\n' ' ')"
echo "CONSOLE_HTTP: $(curl -sk --max-time 30 -o /dev/null -w '%%{http_code}' https://%s)"`,
				apiHost, consoleHost, apiHost, consoleHost)
			pod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: podName, Namespace: namespace},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name:            "probe",
						Image:           "quay.io/curl/curl:latest",
						Command:         []string{"sh", "-c", probe},
						SecurityContext: restrictedSecurityContext(),
					}},
					RestartPolicy: corev1.RestartPolicyNever,
				},
			}
			_, err = tc.HCKubeClient().CoreV1().Pods(namespace).Create(ctx, pod, metav1.CreateOptions{})
			Expect(err).NotTo(HaveOccurred(), "creating probe pod")

			err = wait.PollUntilContextTimeout(ctx, 5*time.Second, 3*time.Minute, true, func(ctx context.Context) (bool, error) {
				p, err := tc.HCKubeClient().CoreV1().Pods(namespace).Get(ctx, podName, metav1.GetOptions{})
				if err != nil {
					return false, err
				}
				return p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed, nil
			})
			Expect(err).NotTo(HaveOccurred(), "probe pod did not complete in time")

			finalPod, err := tc.HCKubeClient().CoreV1().Pods(namespace).Get(ctx, podName, metav1.GetOptions{})
			Expect(err).NotTo(HaveOccurred())
			Expect(finalPod.Status.Phase).To(Equal(corev1.PodSucceeded), "probe pod failed")

			logs, err := tc.HCKubeClient().CoreV1().Pods(namespace).GetLogs(podName, &corev1.PodLogOptions{}).
				Do(ctx).Raw()
			Expect(err).NotTo(HaveOccurred(), "reading probe pod logs")
			GinkgoWriter.Printf("probe output:\n%s\n", logs)

			By("Asserting the API server resolves to a private address")
			apiDNS := verifiers.ExtractGetentAddresses(probeValue(string(logs), "API_DNS"))
			Expect(verifiers.AllPrivateIPv4(apiDNS)).To(BeTrue(),
				"API server %s must resolve to private addresses from inside the cluster, got %v", apiHost, apiDNS)

			By("Asserting the console route resolves to a private address")
			consoleDNS := verifiers.ExtractGetentAddresses(probeValue(string(logs), "CONSOLE_DNS"))
			Expect(verifiers.AllPrivateIPv4(consoleDNS)).To(BeTrue(),
				"console route %s must resolve to private addresses from inside the cluster, got %v", consoleHost, consoleDNS)

			By("Asserting the API server serves /version over the private endpoint")
			Expect(probeValue(string(logs), "API_HTTP")).To(ContainSubstring("major"), "API /version response")

			By("Asserting the console route is served through the private ingress")
			Expect(probeValue(string(logs), "CONSOLE_HTTP")).To(MatchRegexp(`^[23]\d\d$`),
				"console route HTTP status")
		})
	})

// probeValue extracts the value of a "KEY: value" line from the probe pod's
// logs.
func probeValue(logs, key string) string {
	for _, line := range strings.Split(string(logs), "\n") {
		if value, found := strings.CutPrefix(line, key+": "); found {
			return value
		}
	}
	return ""
}

// ── Platform plane: AVO VPC endpoints ───────────────────────────────────────

var _ = Describe("PrivateLink: VPC Endpoints",
	labels.Medium, labels.Positive, labels.HCP, labels.PrivateLink, labels.ManagementPlane, labels.MCAccess, func() {
		BeforeEach(func() {
			skipUnlessPrivateCluster()
		})

		It("should have AVO VPC endpoints Available", func(ctx context.Context) {
			tc := framework.NewTestContext(cfg, conn)
			if !tc.HasMCAccess() {
				Skip("MANAGEMENT_CLUSTER_ID not configured, skipping platform plane test")
			}

			By("Initializing management cluster clients")
			Expect(tc.InitMCClients()).To(Succeed())

			ns := tc.HCPNamespaces()
			Expect(ns).NotTo(BeNil(), "could not resolve HCP namespaces on MC")

			By("Verifying VpcEndpoints in " + ns.HCPNamespace)
			Expect(verifiers.VerifyAVOVpcEndpoints(ctx, tc.MCDynamicClient(), ns.HCPNamespace)).To(Succeed())
		})
	})
