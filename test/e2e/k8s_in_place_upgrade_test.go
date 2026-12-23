package e2e

import (
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var _ = Describe("When testing in-place k8s upgrade", Label("in-place-upgrade"), func() {

	BeforeEach(func() {
		osType = strings.ToLower(os.Getenv("OS"))
		Expect(osType).ToNot(Equal(""))
		validateGlobals(specName)

		// We need to override clusterctl apply log folder to avoid getting our credentials exposed.
		clusterctlLogFolder = filepath.Join(os.TempDir(), "target_cluster_logs", bootstrapClusterProxy.GetName())

		// Apply ExtensionConfig for in-place upgrade test
		By("Applying ExtensionConfig for test-extension")
		extensionConfigPath := e2eConfig.MustGetVariable("IN_PLACE_UPGRADE_EXTENSION_CONFIG_PATH")
		if extensionConfigPath == "" {
			extensionConfigPath = filepath.Join("test", "extension", "handlers", "inplaceupdate", "extensionconfig.yaml")
		}
		extensionConfig, err := os.ReadFile(extensionConfigPath)
		Expect(err).ShouldNot(HaveOccurred())
		Expect(CreateOrUpdateWithNamespace(ctx, bootstrapClusterProxy, extensionConfig, "")).ShouldNot(HaveOccurred())
	})
	It("Should create a workload cluster then upgrade k8s in-place", func() {
		By("Apply BMH for workload cluster")
		ApplyBmh(ctx, e2eConfig, bootstrapClusterProxy, namespace, specName)
		Expect(testExtensionSSHPubKey).ToNot(BeEmpty(), "The temporary ssh key of the test-extension is not set")
		GinkgoT().Setenv(testExtensionSSHPubKeyVar, testExtensionSSHPubKey)
		By("Provision Workload cluster")
		targetCluster, _ = CreateTargetCluster(ctx, func() CreateTargetClusterInput {
			return CreateTargetClusterInput{
				E2EConfig:             e2eConfig,
				BootstrapClusterProxy: bootstrapClusterProxy,
				SpecName:              specName,
				ClusterName:           clusterName,
				K8sVersion:            e2eConfig.MustGetVariable("KUBERNETES_VERSION_UPGRADE_FROM"),
				KCPMachineCount:       int64(numberOfControlplane),
				WorkerMachineCount:    int64(numberOfWorkers),
				ClusterctlLogFolder:   clusterctlLogFolder,
				ClusterctlConfigPath:  clusterctlConfigPath,
				OSType:                osType,
				Namespace:             namespace,
			}
		})
		InPlaceUpgrade(ctx, func() InPlaceUpgradeInput {
			return InPlaceUpgradeInput{
				E2EConfig:             e2eConfig,
				BootstrapClusterProxy: bootstrapClusterProxy,
				TargetCluster:         targetCluster,
				SpecName:              specName,
				ClusterName:           clusterName,
				Namespace:             namespace,
				ArtifactFolder:        artifactFolder,
			}
		})
	})

	AfterEach(func() {
		ListBareMetalHosts(ctx, bootstrapClusterProxy.GetClient(), client.InNamespace(namespace))
		ListMetal3Machines(ctx, bootstrapClusterProxy.GetClient(), client.InNamespace(namespace))
		ListMachines(ctx, bootstrapClusterProxy.GetClient(), client.InNamespace(namespace))
		if targetCluster != nil {
			ListNodes(ctx, targetCluster.GetClient())
		}
		DumpSpecResourcesAndCleanup(ctx, specName, bootstrapClusterProxy, targetCluster, artifactFolder, namespace, e2eConfig.GetIntervals, clusterName, clusterctlLogFolder, skipCleanup, clusterctlConfigPath)
	})
})
