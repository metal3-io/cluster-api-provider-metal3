package e2e

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	bmov1alpha1 "github.com/metal3-io/baremetal-operator/apis/metal3.io/v1alpha1"
	infrav1 "github.com/metal3-io/cluster-api-provider-metal3/api/v1beta2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	capi_e2e "sigs.k8s.io/cluster-api/test/e2e"
	framework "sigs.k8s.io/cluster-api/test/framework"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	workDir       = "/opt/metal3-dev-env/"
	capiContract  = "v1beta2"
	capm3Contract = "v1beta2"
)

var (
	clusterctlDownloadURL = "https://github.com/kubernetes-sigs/cluster-api/releases/download/v%s/clusterctl-{OS}-{ARCH}"
	providerCAPIPrefix    = "cluster-api:v%s"
	providerKubeadmPrefix = "kubeadm:v%s"
	providerMetal3Prefix  = "metal3:v%s"
	ironicGoproxy         = "https://proxy.golang.org/github.com/metal3-io/ironic-image/@v/list"
	bmoGoproxy            = "https://proxy.golang.org/github.com/metal3-io/baremetal-operator/@v/list"

	k8sVersion                 string
	managementClusterNamespace string

	// oldWorkerMachine and oldWorkerMetal3Machine identify the worker that the
	// initial CAPM3 version created. markOldWorkerForDeletion sets them.
	oldWorkerMachine       client.ObjectKey
	oldWorkerMetal3Machine client.ObjectKey
)

// upgradeToLatestContract returns the clusterctl upgrade step. It is the same
// as the default upgrade of ClusterctlUpgradeSpec, with a PostUpgrade hook.
func upgradeToLatestContract() []capi_e2e.ClusterctlUpgradeSpecInputUpgrade {
	return []capi_e2e.ClusterctlUpgradeSpecInputUpgrade{
		{
			Contract: clusterv1.GroupVersion.Version,
			// Runs after the MachineDeployment scale up and scale down.
			PostUpgrade: func(clusterProxy framework.ClusterProxy, clusterNamespace, _ string) {
				verifyBMHsAfterOldWorkerDeletion(clusterProxy, clusterNamespace)
			},
		},
	}
}

// Ironic 35.0 -> Ironic 37.0.
var _ = Describe("When testing cluster upgrade from releases (v1.13=>current)", Label("clusterctl-upgrade"), func() {
	minorVersion := "1.13"
	bmoFromRelease := "0.13"
	ironicFromRelease := "35.0"
	irsoFromRelease := "0.10.0"
	bmoToRelease := "0.14"
	ironicToRelease := "37.0"
	irsoToRelease := "LATEST"

	// Use the .99 versions available in the local artifact repository (built from
	// release branch kustomize overlays in e2e_conf.yaml). The old clusterctl binary
	// resolves provider components from the local repo, which only has .99 versions —
	// not the actual released patch versions. Core CAPI providers work because
	// clusterctl has built-in GitHub URLs for them.
	capm3InitVersion := minorVersion + ".99"
	ipamInitVersion := minorVersion + ".99"
	var capiStableRelease string

	BeforeEach(func() {
		k8sVersion = "v1.37.0"
		validateGlobals(specName)
		imageURL, imageChecksum := EnsureImage(e2eConfig, k8sVersion)
		os.Setenv("IMAGE_RAW_CHECKSUM", imageChecksum)
		os.Setenv("IMAGE_RAW_URL", imageURL)
		clusterctlLogFolder = filepath.Join(artifactFolder, bootstrapClusterProxy.GetName())

		var err error
		capiStableRelease, err = capi_e2e.GetStableReleaseOfMinor(ctx, minorVersion)
		Expect(err).ToNot(HaveOccurred(), "Failed to get stable version for CAPI minor release : %s", minorVersion)
	})

	capi_e2e.ClusterctlUpgradeSpec(ctx, func() capi_e2e.ClusterctlUpgradeSpecInput {
		return capi_e2e.ClusterctlUpgradeSpecInput{
			E2EConfig:                       e2eConfig,
			ClusterctlConfigPath:            clusterctlConfigPath,
			BootstrapClusterProxy:           bootstrapClusterProxy,
			ArtifactFolder:                  artifactFolder,
			SkipCleanup:                     skipCleanup,
			InitWithCoreProvider:            fmt.Sprintf(providerCAPIPrefix, capiStableRelease),
			InitWithBootstrapProviders:      []string{fmt.Sprintf(providerKubeadmPrefix, capiStableRelease)},
			InitWithControlPlaneProviders:   []string{fmt.Sprintf(providerKubeadmPrefix, capiStableRelease)},
			InitWithInfrastructureProviders: []string{fmt.Sprintf(providerMetal3Prefix, capm3InitVersion)},
			InitWithIPAMProviders:           []string{fmt.Sprintf(providerMetal3Prefix, ipamInitVersion)},
			InitWithKubernetesVersion:       k8sVersion,
			WorkloadKubernetesVersion:       k8sVersion,
			InitWithBinary:                  fmt.Sprintf(clusterctlDownloadURL, capiStableRelease),
			PreInit: func(clusterProxy framework.ClusterProxy) {
				preInitFunc(clusterProxy, bmoFromRelease, ironicFromRelease, irsoFromRelease)
				// Override capi/capm3 versions exported in preInit
				os.Setenv("CAPI_VERSION", capiContract)
				os.Setenv("CAPM3_VERSION", capm3Contract)
				os.Setenv("KUBECONFIG_BOOTSTRAP", bootstrapClusterProxy.GetKubeconfigPath())
			},
			PostNamespaceCreated: postClusterctlUpgradeNamespaceCreated,
			PreUpgrade: func(clusterProxy framework.ClusterProxy) {
				verifyInitProviderImages(clusterProxy, minorVersion)
				preUpgrade(clusterProxy, bmoToRelease, ironicToRelease, irsoToRelease)
			},
			// Runs after the provider upgrade and before the MachineDeployment scale.
			PostUpgrade: func(clusterProxy framework.ClusterProxy, clusterNamespace, _ string) {
				markOldWorkerForDeletion(clusterProxy, clusterNamespace)
			},
			Upgrades: upgradeToLatestContract(),
			PreCleanupManagementCluster: func(clusterProxy framework.ClusterProxy) {
				preCleanupManagementCluster(clusterProxy, ironicToRelease, irsoToRelease)
			},
			MgmtFlavor:     osType,
			WorkloadFlavor: osType,
		}
	})
})

// Ironic 33.0 -> Ironic 37.0.
var _ = Describe("When testing cluster upgrade from releases (v1.12=>current)", Label("clusterctl-upgrade"), func() {
	minorVersion := "1.12"
	bmoFromRelease := "0.12"
	ironicFromRelease := "33.0"
	irsoFromRelease := "0.9.0"
	bmoToRelease := "0.14"
	ironicToRelease := "37.0"
	irsoToRelease := "LATEST"

	// Use the .99 versions available in the local artifact repository (built from
	// release branch kustomize overlays in e2e_conf.yaml). The old clusterctl binary
	// resolves provider components from the local repo, which only has .99 versions —
	// not the actual released patch versions. Core CAPI providers work because
	// clusterctl has built-in GitHub URLs for them.
	capm3InitVersion := minorVersion + ".99"
	ipamInitVersion := minorVersion + ".99"
	var capiStableRelease string

	BeforeEach(func() {
		k8sVersion = "v1.37.0"
		validateGlobals(specName)
		imageURL, imageChecksum := EnsureImage(e2eConfig, k8sVersion)
		os.Setenv("IMAGE_RAW_CHECKSUM", imageChecksum)
		os.Setenv("IMAGE_RAW_URL", imageURL)
		clusterctlLogFolder = filepath.Join(artifactFolder, bootstrapClusterProxy.GetName())

		var err error
		capiStableRelease, err = capi_e2e.GetStableReleaseOfMinor(ctx, minorVersion)
		Expect(err).ToNot(HaveOccurred(), "Failed to get stable version for CAPI minor release : %s", minorVersion)
	})

	capi_e2e.ClusterctlUpgradeSpec(ctx, func() capi_e2e.ClusterctlUpgradeSpecInput {
		return capi_e2e.ClusterctlUpgradeSpecInput{
			E2EConfig:                       e2eConfig,
			ClusterctlConfigPath:            clusterctlConfigPath,
			BootstrapClusterProxy:           bootstrapClusterProxy,
			ArtifactFolder:                  artifactFolder,
			SkipCleanup:                     skipCleanup,
			InitWithCoreProvider:            fmt.Sprintf(providerCAPIPrefix, capiStableRelease),
			InitWithBootstrapProviders:      []string{fmt.Sprintf(providerKubeadmPrefix, capiStableRelease)},
			InitWithControlPlaneProviders:   []string{fmt.Sprintf(providerKubeadmPrefix, capiStableRelease)},
			InitWithInfrastructureProviders: []string{fmt.Sprintf(providerMetal3Prefix, capm3InitVersion)},
			InitWithIPAMProviders:           []string{fmt.Sprintf(providerMetal3Prefix, ipamInitVersion)},
			InitWithKubernetesVersion:       k8sVersion,
			WorkloadKubernetesVersion:       k8sVersion,
			InitWithBinary:                  fmt.Sprintf(clusterctlDownloadURL, capiStableRelease),
			PreInit: func(clusterProxy framework.ClusterProxy) {
				preInitFunc(clusterProxy, bmoFromRelease, ironicFromRelease, irsoFromRelease)
				// Override capi/capm3 versions exported in preInit
				os.Setenv("CAPI_VERSION", capiContract)
				os.Setenv("CAPM3_VERSION", capm3Contract)
				os.Setenv("KUBECONFIG_BOOTSTRAP", bootstrapClusterProxy.GetKubeconfigPath())
			},
			PostNamespaceCreated: postClusterctlUpgradeNamespaceCreated,
			PreUpgrade: func(clusterProxy framework.ClusterProxy) {
				verifyInitProviderImages(clusterProxy, minorVersion)
				preUpgrade(clusterProxy, bmoToRelease, ironicToRelease, irsoToRelease)
			},
			// Runs after the provider upgrade and before the MachineDeployment scale.
			PostUpgrade: func(clusterProxy framework.ClusterProxy, clusterNamespace, _ string) {
				markOldWorkerForDeletion(clusterProxy, clusterNamespace)
			},
			Upgrades: upgradeToLatestContract(),
			PreCleanupManagementCluster: func(clusterProxy framework.ClusterProxy) {
				preCleanupManagementCluster(clusterProxy, ironicToRelease, irsoToRelease)
			},
			MgmtFlavor:     osType,
			WorkloadFlavor: osType,
		}
	})
})

// postClusterctlUpgradeNamespaceCreated is a hook function that should be called from ClusterctlUpgradeSpec after creating
// the namespace, it creates the needed bmhs in namespace hosting the cluster.
func postClusterctlUpgradeNamespaceCreated(clusterProxy framework.ClusterProxy, clusterNamespace string) {
	// Check which from which cluster creation this call is coming
	// if isBootstrapProxy==true then this call when creating the management else we are creating the workload.
	isBootstrapProxy := !strings.HasPrefix(clusterProxy.GetName(), "clusterctl-upgrade")
	if isBootstrapProxy {
		managementClusterNamespace = clusterNamespace
		// Apply secrets and bmhs for [node_0 and node_1] in the management cluster to host the target management cluster
		for i := range 2 {
			resource, err := os.ReadFile(filepath.Join(workDir, fmt.Sprintf("bmhs/node_%d.yaml", i)))
			Expect(err).ShouldNot(HaveOccurred())
			Expect(CreateOrUpdateWithNamespace(ctx, clusterProxy, resource, clusterNamespace)).ShouldNot(HaveOccurred())
		}
		clusterClient := clusterProxy.GetClient()
		ListBareMetalHosts(ctx, clusterClient, client.InNamespace(clusterNamespace))
		WaitForNumBmhInState(ctx, bmov1alpha1.StateAvailable, WaitForNumInput{
			Client:    clusterClient,
			Options:   []client.ListOption{client.InNamespace(clusterNamespace)},
			Replicas:  2,
			Intervals: e2eConfig.GetIntervals(specName, "wait-bmh-available"),
		})
		ListBareMetalHosts(ctx, clusterClient, client.InNamespace(clusterNamespace))
	} else {
		// Apply secrets and bmhs for [node_2, node_3 and node_4] in the management cluster to host workload cluster
		for i := 2; i < 5; i++ {
			resource, err := os.ReadFile(filepath.Join(workDir, fmt.Sprintf("bmhs/node_%d.yaml", i)))
			Expect(err).ShouldNot(HaveOccurred())
			Expect(CreateOrUpdateWithNamespace(ctx, clusterProxy, resource, clusterNamespace)).ShouldNot(HaveOccurred())
		}
		clusterClient := clusterProxy.GetClient()
		ListBareMetalHosts(ctx, clusterClient, client.InNamespace(clusterNamespace))
		WaitForNumBmhInState(ctx, bmov1alpha1.StateAvailable, WaitForNumInput{
			Client:    clusterClient,
			Options:   []client.ListOption{client.InNamespace(clusterNamespace)},
			Replicas:  3,
			Intervals: e2eConfig.GetIntervals(specName, "wait-bmh-available"),
		})
		ListBareMetalHosts(ctx, clusterClient, client.InNamespace(clusterNamespace))
	}
	ListBareMetalHosts(ctx, bootstrapClusterProxy.GetClient(), client.InNamespace(clusterNamespace))
}

// preInitFunc hook function that should be called from ClusterctlUpgradeSpec before init the management cluster
// it installs certManager, BMO and Ironic and overrides the default IPs for the workload cluster.
func preInitFunc(clusterProxy framework.ClusterProxy, bmoRelease string, ironicRelease string, irsoRelease string) {
	installCertManager := func(clusterProxy framework.ClusterProxy) {
		certManagerLink := fmt.Sprintf("https://github.com/cert-manager/cert-manager/releases/download/%s/cert-manager.yaml", e2eConfig.MustGetVariable("CERT_MANAGER_RELEASE"))
		err := DownloadFile("/tmp/certManager.yaml", certManagerLink)
		Expect(err).ToNot(HaveOccurred(), "Unable to download certmanager manifest")
		certManagerYaml, err := os.ReadFile("/tmp/certManager.yaml")
		Expect(err).ShouldNot(HaveOccurred())
		Expect(clusterProxy.CreateOrUpdate(ctx, certManagerYaml)).To(Succeed())

		By("Wait for cert-manager pods to be available")
		deploymentNameList := make([]string, 0, 3)
		deploymentNameList = append(deploymentNameList, "cert-manager", "cert-manager-cainjector", "cert-manager-webhook")
		clientSet := clusterProxy.GetClientSet()
		for _, name := range deploymentNameList {
			deployment, err := clientSet.AppsV1().Deployments("cert-manager").Get(ctx, name, metav1.GetOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to get the deployment %s in namespace %s \n error message: %s", name, "cert-manager", err)
			framework.WaitForDeploymentsAvailable(ctx, framework.WaitForDeploymentsAvailableInput{
				Getter:     clusterProxy.GetClient(),
				Deployment: deployment,
			}, e2eConfig.GetIntervals(specName, "wait-all-pod-to-be-running-on-target-cluster")...)
		}
		By("Checking that cert-manager is functioning, by creating a self-signed certificate")
		// Create an issuer and certificate to ensure that cert-manager is ready.
		Eventually(func() error {
			return BuildAndApplyKustomization(ctx, &BuildAndApplyKustomizationInput{
				ClusterProxy:  clusterProxy,
				Kustomization: "data/cert-manager-test",
			})
		}, e2eConfig.GetIntervals(specName, "wait-controllers")...).Should(Succeed())
		// Wait for and check that the certificate becomes ready.
		certKey := client.ObjectKey{
			Name:      "my-selfsigned-cert",
			Namespace: "test",
		}
		testCert := new(unstructured.Unstructured)
		testCert.SetAPIVersion("cert-manager.io/v1")
		testCert.SetKind("Certificate")
		Eventually(func() error {
			if err := clusterProxy.GetClient().Get(ctx, certKey, testCert); err != nil {
				return err
			}
			conditions, found, err := unstructured.NestedSlice(testCert.Object, "status", "conditions")
			if err != nil {
				return err
			}
			if !found {
				return errors.New("certificate doesn't have status.conditions (yet)")
			}
			// There is only one condition (Ready) on certificates.
			condType, ok := conditions[0].(map[string]any)["type"]
			if !ok {
				return errors.New("unexpected condition type")
			}
			condStatus, ok := conditions[0].(map[string]any)["status"]
			if !ok {
				return errors.New("unexpected condition status")
			}
			if condType == "Ready" && condStatus == "True" {
				return nil
			}
			condMessage, ok := conditions[0].(map[string]any)["message"]
			if !ok {
				return errors.New("unexpected condition message")
			}
			return fmt.Errorf("certificate is not ready, type: %s, status: %s, message: %s", condType, condStatus, condMessage)
		}, e2eConfig.GetIntervals(specName, "wait-deployment")...).Should(Succeed())
		// Delete test namespace
		Expect(clusterProxy.GetClientSet().CoreV1().Namespaces().Delete(ctx, "test", metav1.DeleteOptions{})).To(Succeed())
	}

	By("Fetch manifest for bootstrap cluster")
	err := FetchManifests(clusterProxy, filepath.Join(artifactFolder, clusterProxy.GetName(), "preInit-manifest"))
	if err != nil {
		Logf("Error fetching manifests for bootstrap cluster: %v", err)
	}

	By("Fetch target cluster kubeconfig for target cluster log collection")
	kconfigPathWorkload := clusterProxy.GetKubeconfigPath()
	os.Setenv("KUBECONFIG_WORKLOAD", kconfigPathWorkload)
	Logf("Save kubeconfig in temp folder for project-infra target log collection")
	kubeconfigPathTemp := "/tmp/kubeconfig-test1.yaml"
	cmd := exec.CommandContext(context.Background(), "cp", kconfigPathWorkload, kubeconfigPathTemp) // #nosec G204:gosec
	stdoutStderr, er := cmd.CombinedOutput()
	Expect(er).ToNot(HaveOccurred(), "Cannot fetch target cluster kubeconfig: %s", stdoutStderr)
	// install certmanager
	installCertManager(clusterProxy)
	// Remove ironic
	Byf("Remove Ironic from cluster : %s", bootstrapClusterProxy.GetName())
	bootstrapCluster := os.Getenv("BOOTSTRAP_CLUSTER")
	ironicDeploymentType := IronicDeploymentTypeIrSO
	if bootstrapCluster == Kind {
		ironicDeploymentType = IronicDeploymentTypeLocal
	}
	removeIronic(ctx, func() RemoveIronicInput {
		return RemoveIronicInput{
			ClusterProxy:      bootstrapClusterProxy,
			DeploymentType:    ironicDeploymentType,
			Namespace:         e2eConfig.MustGetVariable(ironicNamespace),
			E2EConfig:         e2eConfig,
			IsDevEnvUninstall: true,
		}
	})
	// install ironic
	Byf("Install IRSO with ironic version %s in the target management cluster: %s", ironicRelease, clusterProxy.GetName())
	ironicKustomization := e2eConfig.MustGetVariable("IRSO_IRONIC_" + ironicRelease)
	irsoKustomizePath := e2eConfig.MustGetVariable("IRSO_OPERATOR_" + irsoRelease)
	irsoDeployLogFolder := filepath.Join(artifactFolder, clusterProxy.GetName(), "ironic-deploy-logs-preinit")
	err = InstallIRSO(ctx, InstallIRSOInput{
		E2EConfig:             e2eConfig,
		ClusterProxy:          clusterProxy,
		IronicNamespace:       e2eConfig.MustGetVariable(ironicNamespace),
		ClusterName:           clusterProxy.GetName(),
		IrsoOperatorKustomize: irsoKustomizePath,
		IronicKustomize:       ironicKustomization,
		LogPath:               irsoDeployLogFolder,
	})
	Expect(err).NotTo(HaveOccurred())

	// install bmo
	Byf("Install BMO version %s in the target management cluster: %s", bmoRelease, clusterProxy.GetName())
	bmoDeployLogFolder := filepath.Join(clusterLogCollectionBasePath, clusterProxy.GetName(), "bmo-deploy-logs")
	bmoKustomizePath := "BMO_RELEASE_" + bmoRelease
	initBMOKustomization := e2eConfig.MustGetVariable(bmoKustomizePath)
	By(fmt.Sprintf("Installing BMO from kustomization %s on the upgrade cluster", initBMOKustomization))
	err = InstallBMO(ctx, InstallBMOInput{
		E2EConfig:        e2eConfig,
		ClusterProxy:     clusterProxy,
		Namespace:        e2eConfig.MustGetVariable(ironicNamespace),
		BmoKustomization: initBMOKustomization,
		LogFolder:        bmoDeployLogFolder,
		WatchLogs:        true,
	})
	Expect(err).NotTo(HaveOccurred())

	// Export capi/capm3 versions
	os.Setenv("CAPI_VERSION", capiContract)
	os.Setenv("CAPM3_VERSION", capm3Contract)

	// These exports bellow we need them after applying the management cluster template and before
	// applying the workload. if exported before it will break creating the management because it uses v1beta1 templates and default IPs.
	// override default IPs for the workload cluster
	os.Setenv("CLUSTER_APIENDPOINT_HOST", "192.168.111.250")
	os.Setenv("IPAM_EXTERNALV4_POOL_RANGE_START", "192.168.111.201")
	os.Setenv("IPAM_EXTERNALV4_POOL_RANGE_END", "192.168.111.240")
	os.Setenv("IPAM_PROVISIONING_POOL_RANGE_START", "172.22.0.201")
	os.Setenv("IPAM_PROVISIONING_POOL_RANGE_END", "172.22.0.240")
}

// preUpgrade hook should be called from ClusterctlUpgradeSpec before upgrading the management cluster
// it upgrades Ironic and BMO before upgrading the providers.
func preUpgrade(clusterProxy framework.ClusterProxy, bmoUpgradeToRelease string, ironicUpgradeToRelease string, irsoUpgradeToRelease string) {
	err := FetchManifests(clusterProxy, filepath.Join(artifactFolder, clusterProxy.GetName(), "preUpgrade-manifest"))
	if err != nil {
		Logf("Error fetching manifests for bootstrap cluster: %v", err)
	}

	Byf("Upgrade IRSO with ironic version %s in the target management cluster: %s", ironicUpgradeToRelease, clusterProxy.GetName())
	ironicKustomization := e2eConfig.MustGetVariable("IRSO_IRONIC_" + ironicUpgradeToRelease)
	irsoKustomizePath := e2eConfig.MustGetVariable("IRSO_OPERATOR_" + irsoUpgradeToRelease)
	irsoDeployLogFolder := filepath.Join(artifactFolder, clusterProxy.GetName(), "ironic-deploy-logs-preupgrade")
	err = InstallIRSO(ctx, InstallIRSOInput{
		E2EConfig:             e2eConfig,
		ClusterProxy:          clusterProxy,
		IronicNamespace:       e2eConfig.MustGetVariable(ironicNamespace),
		ClusterName:           clusterProxy.GetName(),
		IrsoOperatorKustomize: irsoKustomizePath,
		IronicKustomize:       ironicKustomization,
		LogPath:               irsoDeployLogFolder,
	})
	Expect(err).NotTo(HaveOccurred())

	// install bmo
	Byf("Upgrade BMO with version %s in the target management cluster: %s", bmoUpgradeToRelease, clusterProxy.GetName())
	bmoDeployLogFolder := filepath.Join(clusterLogCollectionBasePath, clusterProxy.GetName(), "bmo-deploy-logs")
	bmoKustomizePath := "BMO_RELEASE_" + bmoUpgradeToRelease
	initBMOKustomization := e2eConfig.MustGetVariable(bmoKustomizePath)
	By(fmt.Sprintf("Upgrading BMO from kustomization %s on the upgrade cluster", initBMOKustomization))
	err = InstallBMO(ctx, InstallBMOInput{
		E2EConfig:        e2eConfig,
		ClusterProxy:     clusterProxy,
		Namespace:        e2eConfig.MustGetVariable(ironicNamespace),
		BmoKustomization: initBMOKustomization,
		LogFolder:        bmoDeployLogFolder,
		WatchLogs:        true,
	})
	Expect(err).NotTo(HaveOccurred())
}

// preCleanupManagementCluster hook should be called from ClusterctlUpgradeSpec before cleaning the target management cluster
// it moves back Ironic to the bootstrap cluster.
func preCleanupManagementCluster(clusterProxy framework.ClusterProxy, ironicRelease string, irsoRelease string) {
	By("Fetch logs from target cluster")
	err := FetchClusterLogs(clusterProxy, clusterLogCollectionBasePath)
	if err != nil {
		Logf("Error: %v", err)
	}

	err = FetchManifests(clusterProxy, filepath.Join(artifactFolder, clusterProxy.GetName(), "preCleanup-manifest"))
	if err != nil {
		Logf("Error fetching manifests for bootstrap cluster: %v", err)
	}
	os.Unsetenv("KUBECONFIG_WORKLOAD")
	os.Unsetenv("KUBECONFIG_BOOTSTRAP")
	bmoIronicNamespace := e2eConfig.MustGetVariable(ironicNamespace)
	// Reinstall ironic
	reInstallIronic := func() {
		By("Reinstate Ironic containers and BMH")
		bootstrapCluster := os.Getenv("BOOTSTRAP_CLUSTER")
		if bootstrapCluster == Kind {
			By("Install Ironic in the source cluster as containers")
			bmoPath := e2eConfig.MustGetVariable("BMOPATH")
			ironicCommand := bmoPath + "/tools/run_local_ironic.sh"
			//#nosec G204 -- We take the BMOPATH from a variable.
			cmd := exec.CommandContext(context.Background(), "sh", "-c", "export CONTAINER_RUNTIME=docker; "+ironicCommand)
			stdoutStderr, err := cmd.CombinedOutput()
			Logf("Output: %s", stdoutStderr)
			Expect(err).ToNot(HaveOccurred(), "Cannot run local ironic")
		} else {
			By("Install IRSO in the bootstrap cluster")
			ironicKustomization := e2eConfig.MustGetVariable("IRSO_IRONIC_" + ironicRelease)
			irsoKustomizePath := e2eConfig.MustGetVariable("IRSO_OPERATOR_" + irsoRelease)
			irsoDeployLogFolder := filepath.Join(artifactFolder, bootstrapClusterProxy.GetName(), "ironic-deploy-logs-reinstall")
			err := InstallIRSO(ctx, InstallIRSOInput{
				E2EConfig:             e2eConfig,
				ClusterProxy:          bootstrapClusterProxy,
				IronicNamespace:       bmoIronicNamespace,
				ClusterName:           bootstrapClusterProxy.GetName(),
				IrsoOperatorKustomize: irsoKustomizePath,
				IronicKustomize:       ironicKustomization,
				LogPath:               irsoDeployLogFolder,
			})
			Expect(err).NotTo(HaveOccurred())
		}
	}
	ironicDeploymentType := IronicDeploymentTypeIrSO
	// TODO(dtantsur): support USE_IRSO in the target cluster
	removeIronic(ctx, func() RemoveIronicInput {
		return RemoveIronicInput{
			ClusterProxy:   clusterProxy,
			DeploymentType: ironicDeploymentType,
			Namespace:      e2eConfig.MustGetVariable(ironicNamespace),
			E2EConfig:      e2eConfig,
		}
	})
	reInstallIronic()

	// Clean env variables set for management upgrade, defaults are set in e2e config file
	// Capi/capm3 versions
	os.Unsetenv("CAPI_VERSION")
	os.Unsetenv("CAPM3_VERSION")
	// The provider id format
	os.Unsetenv("PROVIDER_ID_FORMAT")
	// IPs
	os.Unsetenv("CLUSTER_APIENDPOINT_HOST")
	os.Unsetenv("IPAM_EXTERNALV4_POOL_RANGE_START")
	os.Unsetenv("IPAM_EXTERNALV4_POOL_RANGE_END")
	os.Unsetenv("IPAM_PROVISIONING_POOL_RANGE_START")
	os.Unsetenv("IPAM_PROVISIONING_POOL_RANGE_END")
}

// markOldWorkerForDeletion is the ClusterctlUpgradeSpec PostUpgrade hook. It
// runs before the MachineDeployment scale up and scale down. It puts the
// delete-machine annotation on the worker that the initial CAPM3 version
// created. Then the scale down deletes this worker, and not the new worker.
func markOldWorkerForDeletion(clusterProxy framework.ClusterProxy, clusterNamespace string) {
	c := clusterProxy.GetClient()

	By("Marking the worker Machine from the initial CAPM3 version for deletion")
	machines := &clusterv1.MachineList{}
	Expect(c.List(ctx, machines, client.InNamespace(clusterNamespace),
		client.HasLabels{clusterv1.MachineDeploymentNameLabel})).To(Succeed())
	Expect(machines.Items).To(HaveLen(1), "expected exactly one worker Machine before the scale up")

	machine := &machines.Items[0]
	oldWorkerMachine = client.ObjectKeyFromObject(machine)
	oldWorkerMetal3Machine = client.ObjectKey{Namespace: clusterNamespace, Name: machine.Spec.InfrastructureRef.Name}

	patch := client.MergeFrom(machine.DeepCopy())
	if machine.Annotations == nil {
		machine.Annotations = map[string]string{}
	}
	machine.Annotations[clusterv1.DeleteMachineAnnotation] = ""
	Expect(c.Patch(ctx, machine, patch)).To(Succeed())
	Logf("Marked Machine %s (Metal3Machine %s) for deletion", oldWorkerMachine.Name, oldWorkerMetal3Machine.Name)
	ListBareMetalHosts(ctx, c, client.InNamespace(clusterNamespace))
}

// verifyBMHsAfterOldWorkerDeletion is the PostUpgrade hook of the upgrade step.
// It runs after the scale down deleted the worker from markOldWorkerForDeletion.
// CAPM3 must release the BareMetalHost of that worker and must not delete it.
// After the upgrade, no BareMetalHost can have a Metal3Machine owner reference,
// because the garbage collector then deletes the host with the Metal3Machine.
func verifyBMHsAfterOldWorkerDeletion(clusterProxy framework.ClusterProxy, clusterNamespace string) {
	c := clusterProxy.GetClient()
	// The workload cluster uses node-2, node-3 and node-4.
	const expectedBMHs = 3

	By("Waiting for the old worker Machine and Metal3Machine to be deleted")
	Eventually(func(g Gomega) {
		err := c.Get(ctx, oldWorkerMachine, &clusterv1.Machine{})
		g.Expect(apierrors.IsNotFound(err)).To(BeTrue(), "Machine %s still exists", oldWorkerMachine.Name)
		err = c.Get(ctx, oldWorkerMetal3Machine, &infrav1.Metal3Machine{})
		g.Expect(apierrors.IsNotFound(err)).To(BeTrue(), "Metal3Machine %s still exists", oldWorkerMetal3Machine.Name)
	}, e2eConfig.GetIntervals(specName, "wait-machine-deleting")...).Should(Succeed())

	By("Verifying that no BareMetalHost is deleted together with the old worker")
	// The garbage collector deletes a dependent object a short time after its owner.
	Consistently(func(g Gomega) {
		bmhs := &bmov1alpha1.BareMetalHostList{}
		g.Expect(c.List(ctx, bmhs, client.InNamespace(clusterNamespace))).To(Succeed())
		g.Expect(bmhs.Items).To(HaveLen(expectedBMHs), "a BareMetalHost was deleted")
		for _, bmh := range bmhs.Items {
			g.Expect(bmh.DeletionTimestamp.IsZero()).To(BeTrue(),
				"BareMetalHost %s is deleted, owner references: %v", bmh.Name, bmh.OwnerReferences)
		}
	}, "1m", "5s").Should(Succeed())

	By("Waiting for the released BareMetalHost to become available")
	WaitForNumBmhInState(ctx, bmov1alpha1.StateAvailable, WaitForNumInput{
		Client:    c,
		Options:   []client.ListOption{client.InNamespace(clusterNamespace)},
		Replicas:  1,
		Intervals: e2eConfig.GetIntervals(specName, "wait-bmh-available"),
	})
	ListBareMetalHosts(ctx, c, client.InNamespace(clusterNamespace))

	By("Verifying that no BareMetalHost has a Metal3Machine owner reference")
	Eventually(func(g Gomega) {
		bmhs := &bmov1alpha1.BareMetalHostList{}
		g.Expect(c.List(ctx, bmhs, client.InNamespace(clusterNamespace))).To(Succeed())
		for _, bmh := range bmhs.Items {
			for _, ref := range bmh.OwnerReferences {
				gv, err := schema.ParseGroupVersion(ref.APIVersion)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(gv.Group == infrav1.GroupVersion.Group && ref.Kind == "Metal3Machine").To(BeFalse(),
					"BareMetalHost %s has owner reference to Metal3Machine %s", bmh.Name, ref.Name)
			}
		}
	}, "2m", "10s").Should(Succeed())
}

// verifyInitProviderImages makes sure that the management cluster runs the
// CAPM3 and IPAM controllers of the initial release branch before the upgrade.
// The release branch manifests set the :main image, so the e2e overlays must
// override the tag. If they do not, the test starts from main controllers and
// does not test the upgrade from the old version.
func verifyInitProviderImages(clusterProxy framework.ClusterProxy, minorVersion string) {
	By("Verifying that the CAPM3 and IPAM controllers use the release-" + minorVersion + " images")
	controllers := []struct {
		namespace, name, image string
	}{
		{"capm3-system", "capm3-controller-manager", "quay.io/metal3-io/cluster-api-provider-metal3"},
		{"metal3-ipam-system", "ipam-controller-manager", "quay.io/metal3-io/ip-address-manager"},
	}
	for _, ctrl := range controllers {
		deployment := &appsv1.Deployment{}
		Expect(clusterProxy.GetClient().Get(ctx,
			client.ObjectKey{Namespace: ctrl.namespace, Name: ctrl.name}, deployment)).To(Succeed())
		expected := ctrl.image + ":release-" + minorVersion
		found := false
		for _, container := range deployment.Spec.Template.Spec.Containers {
			if !strings.HasPrefix(container.Image, ctrl.image+":") && !strings.HasPrefix(container.Image, ctrl.image+"@") {
				continue
			}
			found = true
			Expect(container.Image).To(Equal(expected),
				"Deployment %s/%s container %s uses the wrong image", ctrl.namespace, ctrl.name, container.Name)
		}
		Expect(found).To(BeTrue(), "Deployment %s/%s has no container with image %s", ctrl.namespace, ctrl.name, ctrl.image)
		Logf("Deployment %s/%s uses image %s", ctrl.namespace, ctrl.name, expected)
	}
}
