//go:build E2Etests

package e2e

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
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

// Proxy row of the ROSAENG-308 provision x validate matrix (ROSAENG-63352).
//
// The cluster is provisioned with http_proxy/https_proxy pointing at a bastion
// host running squid (aws-provision-bastionhost + ENABLE_PROXY=true), so all
// cluster egress — image pulls, builds, workload traffic — routes through the
// proxy. The specs self-select via FEATURE_PROXY (the feature_flags.proxy
// contract flag publish-contract records); non-proxy rows skip cleanly.
//
// The routing assertion is the core of the row: a pod inside the cluster asks
// an external IP-echo service which address it is seen from, and the answer
// must be the bastion's public address — proving egress traverses the proxy
// rather than the cluster's own NAT gateway.

// skipUnlessProxy gates the suite on the contract flag recorded by the
// provisioner head (feature_flags.proxy, exported as FEATURE_PROXY).
func skipUnlessProxy() {
	if cfg.ClusterID == "" {
		Skip("CLUSTER_ID not set")
	}
	if os.Getenv("FEATURE_PROXY") != "true" {
		Skip("Cluster is not proxy-enabled (feature_flags.proxy not set)")
	}
}

// egressProbePod returns a pod that pulls its image from a public registry and
// reports the external address the cluster egress is seen from when using the
// cluster's proxy. Plain pods do NOT inherit the cluster-wide proxy env (only
// builds and platform components do — verified live), so the proxy env is set
// explicitly from the cluster's own proxy configuration.
func egressProbePod(namespace, name, httpProxy, httpsProxy string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				// Pulling this image through the proxy is itself part of the
				// assertion: public-registry image pulls must work.
				Name:  "egress-probe",
				Image: "quay.io/curl/curl:latest",
				Command: []string{"sh", "-c",
					"curl -s --max-time 30 https://api.ipify.org && echo"},
				Env: []corev1.EnvVar{
					{Name: "http_proxy", Value: httpProxy},
					{Name: "https_proxy", Value: httpsProxy},
					{Name: "no_proxy", Value: "localhost,127.0.0.1,.svc,.cluster.local"},
				},
				SecurityContext: restrictedSecurityContext(),
			}},
			RestartPolicy: corev1.RestartPolicyNever,
		},
	}
}

// waitForPodCompletion waits for a Never-restarted pod to reach a terminal
// phase and returns it.
func waitForPodCompletion(ctx context.Context, tc *framework.TestContext, namespace, name string) (*corev1.Pod, error) {
	var final *corev1.Pod
	err := wait.PollUntilContextTimeout(ctx, 5*time.Second, 3*time.Minute, true, func(ctx context.Context) (bool, error) {
		p, err := tc.HCKubeClient().CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		final = p
		return p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed, nil
	})
	return final, err
}

var _ = Describe("Proxy: Egress",
	labels.Medium, labels.Positive, labels.HCP, labels.Proxy, labels.CustomerFeatures, labels.DataPlane, func() {
		BeforeEach(func() {
			skipUnlessProxy()
		})

		It("should report the proxy configuration via OCM", func(ctx context.Context) {
			tc := framework.NewTestContext(cfg, conn)

			By("Querying the cluster's proxy configuration")
			resp, err := tc.Connection().ClustersMgmt().V1().Clusters().Cluster(cfg.ClusterID).Get().SendContext(ctx)
			Expect(err).NotTo(HaveOccurred(), "getting cluster from OCM")
			proxy := resp.Body().Proxy()
			Expect(proxy).NotTo(BeNil(), "cluster has no proxy configuration")
			Expect(proxy.Empty()).To(BeFalse(), "cluster proxy configuration is empty")

			// The URLs carry credentials; assert structure, never print them.
			for name, raw := range map[string]string{
				"http_proxy":  proxy.HTTPProxy(),
				"https_proxy": proxy.HTTPSProxy(),
			} {
				Expect(raw).NotTo(BeEmpty(), "%s is not set", name)
				parsed, err := url.Parse(raw)
				Expect(err).NotTo(HaveOccurred(), "parsing %s", name)
				Expect(parsed.Hostname()).NotTo(BeEmpty(), "%s has no host", name)
				GinkgoWriter.Printf("%s: scheme=%s host=%s (credentials redacted)\n",
					name, parsed.Scheme, parsed.Hostname())
			}

			By("Cross-checking the in-cluster proxy resource against the OCM configuration")
			// The proxy.config.openshift.io cluster resource is what the
			// in-cluster components (and the build-side env injection) are
			// actually configured from; it must match what OCM was told.
			// The values may carry credentials — compare them, never print them.
			Expect(tc.InitHCClients()).To(Succeed())
			proxyCfgGVR := schema.GroupVersionResource{
				Group:    "config.openshift.io",
				Version:  "v1",
				Resource: "proxies",
			}
			proxyCR, err := tc.HCDynamicClient().Resource(proxyCfgGVR).Get(ctx, "cluster", metav1.GetOptions{})
			Expect(err).NotTo(HaveOccurred(), "getting the proxy.config.openshift.io cluster resource")
			httpProxyCR, _, err := unstructured.NestedString(proxyCR.Object, "spec", "httpProxy")
			Expect(err).NotTo(HaveOccurred(), "reading httpProxy from the in-cluster proxy resource")
			httpsProxyCR, _, err := unstructured.NestedString(proxyCR.Object, "spec", "httpsProxy")
			Expect(err).NotTo(HaveOccurred(), "reading httpsProxy from the in-cluster proxy resource")
			Expect(httpProxyCR).To(Equal(proxy.HTTPProxy()),
				"the in-cluster proxy resource's httpProxy must match the OCM proxy configuration")
			Expect(httpsProxyCR).To(Equal(proxy.HTTPSProxy()),
				"the in-cluster proxy resource's httpsProxy must match the OCM proxy configuration")
			GinkgoWriter.Println("proxy.config.openshift.io cluster resource matches the OCM proxy configuration")
		})

		It("should route egress through the proxy", func(ctx context.Context) {
			// The bastion's public address (DNS name) comes from the
			// aws-provision-bastionhost step via the contract; without it the
			// routing cannot be attributed, so the spec skips.
			bastion := os.Getenv("BASTION_PUBLIC_ADDRESS")
			if bastion == "" {
				Skip("BASTION_PUBLIC_ADDRESS not set — cannot attribute the egress address to the bastion")
			}
			resolveCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			bastionIPs, err := net.DefaultResolver.LookupHost(resolveCtx, bastion)
			cancel()
			Expect(err).NotTo(HaveOccurred(), "resolving the bastion address %s", bastion)
			GinkgoWriter.Printf("bastion %s resolves to %v\n", bastion, bastionIPs)

			tc := framework.NewTestContext(cfg, conn)
			By("Initializing hosted cluster clients")
			Expect(tc.InitHCClients()).To(Succeed())

			By("Reading the cluster's proxy configuration from OCM")
			resp, err := tc.Connection().ClustersMgmt().V1().Clusters().Cluster(cfg.ClusterID).Get().SendContext(ctx)
			Expect(err).NotTo(HaveOccurred(), "getting cluster from OCM")
			proxy := resp.Body().Proxy()
			Expect(proxy).NotTo(BeNil(), "cluster has no proxy configuration")
			Expect(proxy.HTTPProxy()).NotTo(BeEmpty(), "http_proxy is not set")
			Expect(proxy.HTTPSProxy()).NotTo(BeEmpty(), "https_proxy is not set")

			namespace := "e2e-proxy-egress"
			By("Creating probe namespace " + namespace)
			cleanup, err := framework.CreateTestNamespace(ctx, tc.HCKubeClient(), namespace)
			if cleanup != nil {
				DeferCleanup(cleanup)
			}
			Expect(err).NotTo(HaveOccurred(), "creating probe namespace")

			By("Running the egress probe pod (public image pull + external IP echo through the proxy)")
			podName := "proxy-egress-probe"
			_, err = tc.HCKubeClient().CoreV1().Pods(namespace).Create(ctx,
				egressProbePod(namespace, podName, proxy.HTTPProxy(), proxy.HTTPSProxy()),
				metav1.CreateOptions{})
			Expect(err).NotTo(HaveOccurred(), "creating egress probe pod")

			finalPod, err := waitForPodCompletion(ctx, tc, namespace, podName)
			Expect(err).NotTo(HaveOccurred(), "egress probe pod did not complete in time")
			Expect(finalPod.Status.Phase).To(Equal(corev1.PodSucceeded), "egress probe pod failed")

			logs, err := tc.HCKubeClient().CoreV1().Pods(namespace).GetLogs(podName, &corev1.PodLogOptions{}).
				Do(ctx).Raw()
			Expect(err).NotTo(HaveOccurred(), "reading egress probe logs")
			GinkgoWriter.Printf("egress probe reports: %s\n", string(logs))

			By("Asserting the egress address is the bastion's")
			egressIP := verifiers.ExtractEgressIP(string(logs))
			Expect(egressIP).NotTo(BeNil(), "the IP-echo service did not return an address")
			found := false
			for _, b := range bastionIPs {
				bip := net.ParseIP(b)
				if bip != nil && bip.Equal(egressIP) {
					found = true
				}
			}
			Expect(found).To(BeTrue(),
				"cluster egress must be seen as the bastion address %v, got %s — traffic is not routing through the proxy",
				bastionIPs, egressIP)
		})

		It("should run builds through the proxy", func(ctx context.Context) {
			tc := framework.NewTestContext(cfg, conn)
			By("Initializing hosted cluster clients")
			Expect(tc.InitHCClients()).To(Succeed())

			namespace := "e2e-proxy-build"
			By("Creating build namespace " + namespace)
			cleanup, err := framework.CreateTestNamespace(ctx, tc.HCKubeClient(), namespace)
			if cleanup != nil {
				DeferCleanup(cleanup)
			}
			Expect(err).NotTo(HaveOccurred(), "creating build namespace")

			By("Creating the output ImageStream (a bare Build's ImageStreamTag output cannot resolve without it)")
			imageStreamGVR := schema.GroupVersionResource{
				Group:    "image.openshift.io",
				Version:  "v1",
				Resource: "imagestreams",
			}
			imageStream := &unstructured.Unstructured{
				Object: map[string]any{
					"apiVersion": "image.openshift.io/v1",
					"kind":       "ImageStream",
					"metadata":   map[string]any{"name": "proxy-build"},
				},
			}
			_, err = tc.HCDynamicClient().Resource(imageStreamGVR).Namespace(namespace).
				Create(ctx, imageStream, metav1.CreateOptions{})
			Expect(err).NotTo(HaveOccurred(), "creating image stream")

			By("Creating a Docker build that pulls a public base image and reaches the internet")
			// The build exercises the full proxy path twice: the builder
			// pulls the base image from a public registry, and the RUN step
			// fetches external content. OpenShift injects the cluster-wide
			// proxy env into build pods automatically; the base image must
			// ship a curl that honors it (busybox wget cannot do HTTPS
			// through an HTTP proxy — verified live).
			buildGVR := schema.GroupVersionResource{
				Group:    "build.openshift.io",
				Version:  "v1",
				Resource: "builds",
			}
			build := &unstructured.Unstructured{
				Object: map[string]any{
					"apiVersion": "build.openshift.io/v1",
					"kind":       "Build",
					"metadata":   map[string]any{"name": "proxy-build"},
					"spec": map[string]any{
						"strategy": map[string]any{
							"type": "Docker",
							"dockerStrategy": map[string]any{
								"dockerfilePath": "Dockerfile",
							},
						},
						"source": map[string]any{
							"type": "Dockerfile",
							"dockerfile": "FROM quay.io/curl/curl:latest\n" +
								"RUN curl -s --fail --show-error --max-time 30 https://api.ipify.org > /dev/null\n",
						},
						"output": map[string]any{
							"to": map[string]any{
								"kind": "ImageStreamTag",
								"name": "proxy-build:latest",
							},
						},
					},
				},
			}
			_, err = tc.HCDynamicClient().Resource(buildGVR).Namespace(namespace).
				Create(ctx, build, metav1.CreateOptions{})
			Expect(err).NotTo(HaveOccurred(), "creating build")

			By("Waiting for the build to complete")
			Eventually(func() (string, error) {
				b, err := tc.HCDynamicClient().Resource(buildGVR).Namespace(namespace).
					Get(ctx, "proxy-build", metav1.GetOptions{})
				if err != nil {
					return "", err
				}
				phase, found, err := unstructured.NestedString(b.Object, "status", "phase")
				if err != nil {
					return "", fmt.Errorf("decoding build status.phase: %w", err)
				}
				if !found {
					return "", nil
				}
				switch phase {
				case "Failed", "Error", "Cancelled":
					return "", fmt.Errorf("build ended in phase %s", phase)
				}
				return phase, nil
			}).WithTimeout(8*time.Minute).WithPolling(15*time.Second).Should(Equal("Complete"),
				"the build must pull its public base image and fetch external content through the proxy")

			By("Build completed through the proxy")
		})
	})
