/*
Copyright 2021 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package baremetal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/go-logr/logr"
	bmov1alpha1 "github.com/metal3-io/baremetal-operator/apis/metal3.io/v1alpha1"
	infrav1 "github.com/metal3-io/cluster-api-provider-metal3/api/v1beta2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientfake "k8s.io/client-go/kubernetes/fake"
	clientcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/utils/ptr"
	controlplanev1 "sigs.k8s.io/cluster-api/api/controlplane/kubeadm/v1beta2"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	capierrors "sigs.k8s.io/cluster-api/api/deprecated/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"
)

const (
	testImageURL              = "http://172.22.0.1/images/rhcos-ootpa-latest.qcow2"
	testImageChecksumURL      = "http://172.22.0.1/images/rhcos-ootpa-latest.qcow2.sha256sum"
	testUserDataSecretName    = "worker-user-data"
	testMetaDataSecretName    = "worker-metadata"
	testNetworkDataSecretName = "worker-network-data"
	cpName                    = "cp-pool1"
)

var ProviderID = fmt.Sprintf("metal3://%s/%s/%s", namespaceName, baremetalhostName, metal3machineName)
var defaultBMHUID = types.UID("4d25a2c2-46e4-11ec-81d3-0242ac130003")

var testImageDiskFormat = "raw"

func m3mSpec() *infrav1.Metal3MachineSpec {
	return &infrav1.Metal3MachineSpec{
		ProviderID: ProviderID,
	}
}

func m3mSpecAll() *infrav1.Metal3MachineSpec {
	return &infrav1.Metal3MachineSpec{
		ProviderID: ProviderID,
		UserData: &corev1.SecretReference{
			Name:      metal3machineName + "-user-data",
			Namespace: namespaceName,
		},
		Image: infrav1.Image{
			URL:          testImageURL,
			Checksum:     ptr.To(testImageChecksumURL),
			ChecksumType: "sha512",
			DiskFormat:   testImageDiskFormat,
		},
		HostSelector: &infrav1.HostSelector{},
	}
}

func m3mSecretStatus() *infrav1.Metal3MachineStatus {
	return &infrav1.Metal3MachineStatus{
		UserData: &corev1.SecretReference{
			Name:      metal3machineName + "-user-data",
			Namespace: namespaceName,
		},
		MetaData: &corev1.SecretReference{
			Name:      metal3machineName + "-meta-data",
			Namespace: namespaceName,
		},
		NetworkData: &corev1.SecretReference{
			Name:      metal3machineName + "-network-data",
			Namespace: namespaceName,
		},
	}
}

func m3mSecretStatusNil() *infrav1.Metal3MachineStatus {
	return &infrav1.Metal3MachineStatus{}
}

func consumerRef() *corev1.ObjectReference {
	return &corev1.ObjectReference{
		Name:       metal3machineName,
		Namespace:  namespaceName,
		Kind:       metal3MachineKind,
		APIVersion: infrav1.GroupVersion.String(),
	}
}

func consumerRefSome() *corev1.ObjectReference {
	return &corev1.ObjectReference{
		Name:       "someoneelsesmachine",
		Namespace:  namespaceName,
		Kind:       metal3MachineKind,
		APIVersion: clusterv1.GroupVersion.String(),
	}
}

func expectedImg() *bmov1alpha1.Image {
	return &bmov1alpha1.Image{
		URL:        testImageURL,
		Checksum:   testImageChecksumURL,
		DiskFormat: &testImageDiskFormat,
	}
}

func expectedImgTest() *bmov1alpha1.Image {
	return &bmov1alpha1.Image{
		URL:      testImageURL + "test",
		Checksum: testImageChecksumURL + "test",
	}
}

func expectedCustomDeployTest() *bmov1alpha1.CustomDeploy {
	return &bmov1alpha1.CustomDeploy{
		Method: "test_test",
	}
}

func bmhSpec() *bmov1alpha1.BareMetalHostSpec {
	return &bmov1alpha1.BareMetalHostSpec{
		ConsumerRef: consumerRef(),
		Image: &bmov1alpha1.Image{
			URL: "myimage",
		},
		Online: true,
	}
}

func bmhSpecBMC() *bmov1alpha1.BareMetalHostSpec {
	return &bmov1alpha1.BareMetalHostSpec{
		ConsumerRef: consumerRef(),
		BMC: bmov1alpha1.BMCDetails{
			Address:         "myAddress",
			CredentialsName: "mycredentials",
		},
	}
}

func bmhSpecTestImg() *bmov1alpha1.BareMetalHostSpec {
	return &bmov1alpha1.BareMetalHostSpec{
		ConsumerRef: consumerRef(),
		Image:       expectedImgTest(),
	}
}

func bmhSpecTestCustomDeploy() *bmov1alpha1.BareMetalHostSpec {
	return &bmov1alpha1.BareMetalHostSpec{
		ConsumerRef:  consumerRef(),
		CustomDeploy: expectedCustomDeployTest(),
	}
}

func bmhSpecSomeImg() *bmov1alpha1.BareMetalHostSpec {
	return &bmov1alpha1.BareMetalHostSpec{
		ConsumerRef: consumerRefSome(),
		Image: &bmov1alpha1.Image{
			URL: "someoneelsesimage",
		},
		MetaData:    &corev1.SecretReference{},
		NetworkData: &corev1.SecretReference{},
		UserData:    &corev1.SecretReference{},
		Online:      true,
	}
}

func bmhSpecNoImg() *bmov1alpha1.BareMetalHostSpec {
	return &bmov1alpha1.BareMetalHostSpec{
		ConsumerRef: consumerRef(),
	}
}

func m3mObjectMetaWithValidAnnotations() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:            metal3machineName,
		Namespace:       namespaceName,
		OwnerReferences: []metav1.OwnerReference{},
		Labels: map[string]string{
			clusterv1.ClusterNameLabel: clusterName,
		},
		Annotations: map[string]string{
			HostAnnotation: namespaceName + "/" + baremetalhostName,
		},
	}
}

func bmhObjectMetaWithValidCAPM3PausedAnnotations() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:            baremetalhostName,
		Namespace:       namespaceName,
		OwnerReferences: []metav1.OwnerReference{},
		Labels: map[string]string{
			clusterv1.ClusterNameLabel: clusterName,
		},
		Annotations: map[string]string{
			bmov1alpha1.PausedAnnotation: PausedAnnotationKey,
		},
	}
}

// testRemediationUID is the Metal3Remediation UID used to build the power off
// annotation key in tests.
const testRemediationUID = "8f1c0e3a-0a1b-4f5e-9c2d-7b6a5e4d3c21"

// bmhObjectMetaWithRemediationPowerOffAnnotation returns BMH metadata carrying a
// remediation power off annotation, plus an unrelated reboot-style annotation
// that must survive deletion.
func bmhObjectMetaWithRemediationPowerOffAnnotation() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:            baremetalhostName,
		Namespace:       namespaceName,
		OwnerReferences: []metav1.OwnerReference{},
		Annotations: map[string]string{
			PowerOffAnnotationPrefix + testRemediationUID: `{"mode":"hard"}`,
			// Belongs to someone else. Must not be collateral damage.
			"reboot.metal3.io/some-other-requester": `{"mode":"soft"}`,
			"example.com/keep-me":                   "yes",
		},
	}
}

func bmhObjectMetaWithValidEmptyPausedAnnotations() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:            baremetalhostName,
		Namespace:       namespaceName,
		OwnerReferences: []metav1.OwnerReference{},
		Annotations: map[string]string{
			bmov1alpha1.PausedAnnotation: "",
		},
	}
}

func bmhObjectMetaEmptyAnnotations() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:            baremetalhostName,
		Namespace:       namespaceName,
		OwnerReferences: []metav1.OwnerReference{},
		Annotations:     map[string]string{},
	}
}

func bmhObjectMetaNoAnnotations() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:            baremetalhostName,
		Namespace:       namespaceName,
		OwnerReferences: []metav1.OwnerReference{},
	}
}

func m3mObjectMetaWithInvalidAnnotations() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:            "foobarm3machine",
		Namespace:       namespaceName,
		OwnerReferences: []metav1.OwnerReference{},
		Annotations: map[string]string{
			HostAnnotation: namespaceName + "/wrongvalue",
		},
	}
}

func m3mObjectMetaWithSomeAnnotations() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:            "m3machine",
		Namespace:       namespaceName,
		OwnerReferences: []metav1.OwnerReference{},
		Annotations: map[string]string{
			HostAnnotation: namespaceName + "/somehost",
		},
	}
}

func m3mObjectMetaEmptyAnnotations() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:            "m3machine",
		Namespace:       namespaceName,
		OwnerReferences: []metav1.OwnerReference{},
		Annotations:     map[string]string{},
	}
}

func m3mObjectMetaNoAnnotations() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:            "m3machine",
		Namespace:       namespaceName,
		OwnerReferences: []metav1.OwnerReference{},
	}
}

func machineOwnedByMachineSet() *clusterv1.Machine {
	return &clusterv1.Machine{
		TypeMeta: metav1.TypeMeta{
			APIVersion: clusterv1.GroupVersion.String(),
			Kind:       "Machine",
		},
		ObjectMeta: metav1.ObjectMeta{
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: clusterv1.GroupVersion.String(),
					Kind:       "MachineSet",
					Name:       "ms-test1",
				},
			},
		},
	}
}

func bmhPowerStatus() *bmov1alpha1.BareMetalHostStatus {
	return &bmov1alpha1.BareMetalHostStatus{
		Provisioning: bmov1alpha1.ProvisionStatus{
			State: bmov1alpha1.StateNone,
		},
		PoweredOn: true,
	}
}

func bmhStatus() *bmov1alpha1.BareMetalHostStatus {
	return &bmov1alpha1.BareMetalHostStatus{
		Provisioning: bmov1alpha1.ProvisionStatus{
			State: bmov1alpha1.StateNone,
		},
	}
}

var _ = Describe("Metal3Machine manager", func() {
	DescribeTable("Test Finalizers",
		func(bmMachine infrav1.Metal3Machine) {
			machineMgr, err := NewMachineManager(nil, nil, nil, nil, &bmMachine,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			machineMgr.SetFinalizer()

			Expect(bmMachine.ObjectMeta.Finalizers).To(ContainElement(
				infrav1.MachineFinalizer,
			))

			machineMgr.UnsetFinalizer()

			Expect(bmMachine.ObjectMeta.Finalizers).NotTo(ContainElement(
				infrav1.MachineFinalizer,
			))
		},
		Entry("No finalizers", infrav1.Metal3Machine{}),
		Entry("Additional Finalizers", infrav1.Metal3Machine{
			ObjectMeta: metav1.ObjectMeta{
				Finalizers: []string{"foo"},
			},
		}),
	)

	DescribeTable("Test SetProviderID",
		func(bmMachine infrav1.Metal3Machine) {
			machineMgr, err := NewMachineManager(nil, nil, nil, nil, &bmMachine,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			machineMgr.SetProviderID("correct")

			Expect(bmMachine.Spec.ProviderID).To(Equal("correct"))
		},
		Entry("no ProviderID", infrav1.Metal3Machine{}),
		Entry("existing ProviderID", infrav1.Metal3Machine{
			Spec: infrav1.Metal3MachineSpec{
				ProviderID: "wrong",
			},
			Status: infrav1.Metal3MachineStatus{
				Initialization: infrav1.Metal3MachineInitializationStatus{
					Provisioned: ptr.To(true),
				},
			},
		}),
	)

	type testCaseProvisioned struct {
		M3Machine  infrav1.Metal3Machine
		ExpectTrue bool
	}

	DescribeTable("Test IsProvisioned",
		func(tc testCaseProvisioned) {
			machineMgr, err := NewMachineManager(nil, nil, nil, nil, &tc.M3Machine,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			provisioningState := machineMgr.IsProvisioned()

			Expect(provisioningState).To(Equal(tc.ExpectTrue))
		},
		Entry("provisioned", testCaseProvisioned{
			M3Machine: infrav1.Metal3Machine{
				Spec: infrav1.Metal3MachineSpec{
					ProviderID: "abc",
				},
				Status: infrav1.Metal3MachineStatus{
					Initialization: infrav1.Metal3MachineInitializationStatus{
						Provisioned: ptr.To(true),
					},
					Conditions: []metav1.Condition{
						{
							Type:   infrav1.AssociateMetal3MachineMetaDataCondition,
							Status: metav1.ConditionTrue,
							Reason: infrav1.AssociateMetal3MachineMetaDataSuccessReason,
						},
					},
				},
			},
			ExpectTrue: true,
		}),
		Entry("missing ready", testCaseProvisioned{
			M3Machine: infrav1.Metal3Machine{
				Spec: infrav1.Metal3MachineSpec{
					ProviderID: "abc",
				},
			},
			ExpectTrue: false,
		}),
		Entry("missing providerID", testCaseProvisioned{
			M3Machine: infrav1.Metal3Machine{
				Status: infrav1.Metal3MachineStatus{
					Initialization: infrav1.Metal3MachineInitializationStatus{
						Provisioned: ptr.To(true),
					},
				},
			},
			ExpectTrue: false,
		}),
		Entry("missing ProviderID and ready", testCaseProvisioned{
			M3Machine:  infrav1.Metal3Machine{},
			ExpectTrue: false,
		}),
	)

	type testCaseBootstrapReady struct {
		Machine    clusterv1.Machine
		ExpectTrue bool
	}

	testCaseBootstrapReadySecretName := "secret"
	v1beta1BootstrapReadyTrue := clusterv1.Conditions{
		clusterv1.Condition{Type: clusterv1.BootstrapReadyV1Beta1Condition, Status: corev1.ConditionTrue},
	}
	DescribeTable("Test BootstrapReady",
		func(tc testCaseBootstrapReady) {
			machineMgr, err := NewMachineManager(nil, nil, nil, &tc.Machine, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			bootstrapState := machineMgr.IsBootstrapReady()

			Expect(bootstrapState).To(Equal(tc.ExpectTrue))
		},
		Entry("ready", testCaseBootstrapReady{
			Machine: clusterv1.Machine{
				Spec: clusterv1.MachineSpec{
					Bootstrap: clusterv1.Bootstrap{
						ConfigRef: clusterv1.ContractVersionedObjectReference{
							Name: "abc",
						},
					},
				},
				Status: clusterv1.MachineStatus{
					Deprecated: &clusterv1.MachineDeprecatedStatus{
						V1Beta1: &clusterv1.MachineV1Beta1DeprecatedStatus{
							Conditions: v1beta1BootstrapReadyTrue,
						},
					},
				},
			},
			ExpectTrue: true,
		}),
		Entry("not ready", testCaseBootstrapReady{
			Machine:    clusterv1.Machine{},
			ExpectTrue: false,
		}),
		Entry("ConfigRef defined but condition not set", testCaseBootstrapReady{
			Machine: clusterv1.Machine{
				Spec: clusterv1.MachineSpec{
					Bootstrap: clusterv1.Bootstrap{
						ConfigRef: clusterv1.ContractVersionedObjectReference{
							Name: "abc",
						},
					},
				},
				// No Status.Deprecated.V1Beta1.Conditions set - should return nil from Get()
			},
			ExpectTrue: false,
		}),
		Entry("ready data secret", testCaseBootstrapReady{
			Machine: clusterv1.Machine{
				Spec: clusterv1.MachineSpec{
					Bootstrap: clusterv1.Bootstrap{
						DataSecretName: &testCaseBootstrapReadySecretName,
					},
				},
			},
			ExpectTrue: true,
		}),
	)

	DescribeTable("Test setting errors",
		func(bmMachine infrav1.Metal3Machine) {
			machineMgr, err := NewMachineManager(nil, nil, nil, nil, &bmMachine,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			machineMgr.SetError("abc", capierrors.InvalidConfigurationMachineError)

			Expect(bmMachine.Status.Deprecated).ToNot(BeNil())
			Expect(bmMachine.Status.Deprecated.V1Beta1).ToNot(BeNil())
			Expect(*bmMachine.Status.Deprecated.V1Beta1.FailureReason).To(Equal(
				capierrors.InvalidConfigurationMachineError,
			))
			Expect(*bmMachine.Status.Deprecated.V1Beta1.FailureMessage).To(Equal("abc"))
		},
		Entry("No errors", infrav1.Metal3Machine{}),
		Entry("Overwrite existing error message", infrav1.Metal3Machine{
			Status: infrav1.Metal3MachineStatus{
				Deprecated: &infrav1.Metal3MachineDeprecatedStatus{
					V1Beta1: &infrav1.Metal3MachineV1Beta1DeprecatedStatus{
						FailureMessage: ptr.To("cba"),
					},
				},
			},
		}),
	)

	Describe("Test ChooseHost", func() {

		// Creating the hosts
		hostWithOtherConsRef := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "hostWithOtherConsRef",
				Namespace: namespaceName,
			},
			Spec: bmov1alpha1.BareMetalHostSpec{
				ConsumerRef: &corev1.ObjectReference{
					Name:       "someothermachine",
					Namespace:  namespaceName,
					Kind:       metal3MachineKind,
					APIVersion: infrav1.GroupVersion.String(),
				},
			},
		}

		availableHost := newBareMetalHost("availableHost", &bmov1alpha1.BareMetalHostSpec{}, bmov1alpha1.StateReady, &bmov1alpha1.BareMetalHostStatus{}, true, "metadata", false, "", false)

		hostWithConRef := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "hostWithConRef",
				Namespace: namespaceName,
			},
			Spec: bmov1alpha1.BareMetalHostSpec{
				ConsumerRef: &corev1.ObjectReference{
					Name:       metal3machineName,
					Namespace:  namespaceName,
					Kind:       metal3MachineKind,
					APIVersion: infrav1.GroupVersion.String(),
				},
			},
		}
		hostInOtherNS := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "hostInOtherNS",
				Namespace: "someotherns",
			},
			Status: bmov1alpha1.BareMetalHostStatus{
				Provisioning: bmov1alpha1.ProvisionStatus{
					State: bmov1alpha1.StateAvailable,
				},
			},
		}
		discoveredHost := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "discoveredHost",
				Namespace: namespaceName,
				Labels:    map[string]string{"key1": "value1"},
			},
			Status: bmov1alpha1.BareMetalHostStatus{
				ErrorMessage: "this host is discovered but not usable",
			},
		}
		hostWithLabel := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "hostWithLabel",
				Namespace: namespaceName,
				Labels:    map[string]string{"key1": "value1"},
			},
			Status: bmov1alpha1.BareMetalHostStatus{
				Provisioning: bmov1alpha1.ProvisionStatus{
					State: bmov1alpha1.StateAvailable,
				},
			},
		}
		hostWithFailureDomainLabel := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "hostWithFailureDomainLabel",
				Namespace: namespaceName,
				Labels:    map[string]string{FailureDomainLabelName: "my-fd-1"},
			},
			Status: bmov1alpha1.BareMetalHostStatus{
				Provisioning: bmov1alpha1.ProvisionStatus{
					State: bmov1alpha1.StateAvailable,
				},
			},
		}
		hostWithUnhealthyAnnotation := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "hostWithUnhealthyAnnotation",
				Namespace:   namespaceName,
				Annotations: map[string]string{infrav1.UnhealthyAnnotation: "unhealthy"},
			},
			Status: bmov1alpha1.BareMetalHostStatus{
				Provisioning: bmov1alpha1.ProvisionStatus{
					State: bmov1alpha1.StateAvailable,
				},
			},
		}
		hostWithUnhealthyAnnotationDeprecated := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "hostWithUnhealthyAnnotationDeprecated",
				Namespace:   namespaceName,
				Annotations: map[string]string{infrav1.UnhealthyAnnotationDeprecated: "unhealthy"},
			},
			Status: bmov1alpha1.BareMetalHostStatus{
				Provisioning: bmov1alpha1.ProvisionStatus{
					State: bmov1alpha1.StateAvailable,
				},
			},
		}
		hostWithPausedAnnotation := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "hostWithPausedAnnotation",
				Namespace:   namespaceName,
				Annotations: map[string]string{bmov1alpha1.PausedAnnotation: PausedAnnotationKey},
			},
			Status: bmov1alpha1.BareMetalHostStatus{
				Provisioning: bmov1alpha1.ProvisionStatus{
					State: bmov1alpha1.StateAvailable,
				},
			},
		}
		hostWithNodeReuseLabelSetToCP := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "hostWithNodeReuseLabelSetToCP",
				Namespace: namespaceName,
				Labels:    map[string]string{nodeReuseLabelName: "cp-test1"},
			},
			Spec: bmov1alpha1.BareMetalHostSpec{},
			Status: bmov1alpha1.BareMetalHostStatus{
				Provisioning: bmov1alpha1.ProvisionStatus{
					State: bmov1alpha1.StateAvailable,
				},
			},
		}
		hostWithNodeReuseLabelSetToCPinFailureDomain := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "hostWithNodeReuseLabelSetToCPinFailureDomain",
				Namespace: namespaceName,
				Labels:    map[string]string{nodeReuseLabelName: "cp-test1", FailureDomainLabelName: "my-fd-1"},
			},
			Spec: bmov1alpha1.BareMetalHostSpec{},
			Status: bmov1alpha1.BareMetalHostStatus{
				Provisioning: bmov1alpha1.ProvisionStatus{
					State: bmov1alpha1.StateAvailable,
				},
			},
		}
		hostWithNodeReuseLabelStateNone := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "hostWithNodeReuseLabelStateNone",
				Namespace: namespaceName,
				Labels:    map[string]string{nodeReuseLabelName: "cp-test1"},
			},
			Spec: bmov1alpha1.BareMetalHostSpec{},
			Status: bmov1alpha1.BareMetalHostStatus{
				Provisioning: bmov1alpha1.ProvisionStatus{
					State: bmov1alpha1.StateNone,
				},
			},
		}
		hostWithDeletionTimestamp := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:              "hostWithDeletionTimestamp",
				Namespace:         namespaceName,
				Finalizers:        []string{"test.finalizer"},
				DeletionTimestamp: ptr.To(metav1.Now()),
			},
			Status: bmov1alpha1.BareMetalHostStatus{
				Provisioning: bmov1alpha1.ProvisionStatus{
					State: bmov1alpha1.StateAvailable,
				},
			},
		}

		m3mconfig, infrastructureRef := newConfig("", map[string]string{},
			[]infrav1.HostSelectorRequirement{}, "",
		)
		m3mconfig2, infrastructureRef2 := newConfig("",
			map[string]string{"key1": "value1"}, []infrav1.HostSelectorRequirement{}, "",
		)
		m3mconfig3, infrastructureRef3 := newConfig("",
			map[string]string{"boguskey": "value"}, []infrav1.HostSelectorRequirement{}, "",
		)
		m3mconfig4, infrastructureRef4 := newConfig("", map[string]string{},
			[]infrav1.HostSelectorRequirement{
				{
					Key:      "key1",
					Operator: "in",
					Values:   []string{"abc", "value1", "123"},
				},
			},
			"",
		)
		m3mconfig5, infrastructureRef5 := newConfig("", map[string]string{},
			[]infrav1.HostSelectorRequirement{
				{
					Key:      "key1",
					Operator: "pancakes",
					Values:   []string{"abc", "value1", "123"},
				},
			},
			"",
		)
		m3mconfig6, infrastructureRef6 := newConfig("", map[string]string{},
			[]infrav1.HostSelectorRequirement{}, "my-fd-1",
		)

		type testCaseChooseHost struct {
			Machine             *clusterv1.Machine
			Hosts               *bmov1alpha1.BareMetalHostList
			M3Machine           *infrav1.Metal3Machine
			ExpectedHostName    string
			ExpectedReason      string
			ExpectError         bool
			ExpectRequeue       bool
			FallbackDisabled    bool
			FailureDomainMapped bool
		}

		DescribeTable("Test ChooseHost",
			func(tc testCaseChooseHost) {
				EnableFailureDomainFallback = !tc.FallbackDisabled
				DeferCleanup(func() { EnableFailureDomainFallback = true })
				objects := []client.Object{}
				if tc.Hosts != nil {
					for i := range tc.Hosts.Items {
						objects = append(objects, &tc.Hosts.DeepCopy().Items[i])
					}
				}
				if tc.Machine != nil {
					objects = append(objects, tc.Machine)
				}
				if tc.M3Machine != nil {
					objects = append(objects, tc.M3Machine)
				}
				fakeClient := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(objects...).Build()
				machineMgr, err := NewMachineManager(fakeClient, nil, nil, tc.Machine,
					tc.M3Machine, logr.Discard(),
				)
				Expect(err).NotTo(HaveOccurred())
				machineMgr.SetFailureDomainMapped(tc.FailureDomainMapped)

				result, reason, err := machineMgr.chooseHost(context.TODO())
				if tc.ExpectError {
					Expect(err).To(HaveOccurred())
					if tc.ExpectRequeue {
						Expect(err).To(BeAssignableToTypeOf(ReconcileError{}))
					}
					Expect(result).To(BeNil())
					Expect(reason).To(Equal(tc.ExpectedReason))
					return
				}

				if tc.ExpectedHostName == "" {
					Expect(err).NotTo(HaveOccurred())
					Expect(result).To(BeNil())
					Expect(reason).To(Equal(tc.ExpectedReason))
					return
				}
				Expect(err).NotTo(HaveOccurred())
				Expect(result.Name).To(Equal(tc.ExpectedHostName))
				Expect(reason).To(Equal(tc.ExpectedReason))
			},
			Entry("Pick hostWithNodeReuseLabelSetToCP, which has a matching nodeReuseLabelName", testCaseChooseHost{
				Machine: &clusterv1.Machine{
					ObjectMeta: metav1.ObjectMeta{
						Name:      machineName,
						Namespace: namespaceName,

						OwnerReferences: []metav1.OwnerReference{
							{
								APIVersion: "controlplane.cluster.x-k8s.io/v1beta2",
								Name:       "test1",
								Kind:       "KubeadmControlPlane",
							},
						},
						Labels: map[string]string{
							clusterv1.MachineControlPlaneLabel: "cluster.x-k8s.io/control-plane",
						},
					},
					Spec: clusterv1.MachineSpec{
						InfrastructureRef: *infrastructureRef,
					},
				},
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{hostWithOtherConsRef, *availableHost, hostWithNodeReuseLabelSetToCP}},
				M3Machine:        m3mconfig,
				ExpectedHostName: hostWithNodeReuseLabelSetToCP.Name,
				ExpectedReason:   infrav1.AssociateBareMetalHostViaNodeReuseSuccessReason,
			}),
			Entry("Requeue hostWithNodeReuseLabelStateNone, which has a matching nodeReuseLabelName", testCaseChooseHost{
				Machine: &clusterv1.Machine{
					ObjectMeta: metav1.ObjectMeta{
						Name:      machineName,
						Namespace: namespaceName,

						OwnerReferences: []metav1.OwnerReference{
							{
								APIVersion: "controlplane.cluster.x-k8s.io/v1beta2",
								Name:       "test1",
								Kind:       "KubeadmControlPlane",
							},
						},
						Labels: map[string]string{
							clusterv1.MachineControlPlaneLabel: "cluster.x-k8s.io/control-plane",
						},
					},
					Spec: clusterv1.MachineSpec{
						InfrastructureRef: *infrastructureRef,
					},
				},
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{hostWithOtherConsRef, *availableHost, hostWithNodeReuseLabelStateNone}},
				M3Machine:        m3mconfig,
				ExpectedHostName: "",
				ExpectedReason:   "",
				ExpectError:      true,
				ExpectRequeue:    true,
			}),
			Entry("Pick availableHost which lacks ConsumerRef", testCaseChooseHost{
				Machine:          newMachine(machineName, infrastructureRef),
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{hostWithOtherConsRef, *availableHost}},
				M3Machine:        m3mconfig,
				ExpectedHostName: availableHost.Name,
				ExpectedReason:   infrav1.AssociateBareMetalHostSuccessReason,
			}),
			Entry("Ignore discoveredHost and pick availableHost, which lacks a ConsumerRef",
				testCaseChooseHost{
					Machine:          newMachine(machineName, infrastructureRef),
					Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{discoveredHost, hostWithOtherConsRef, *availableHost}},
					M3Machine:        m3mconfig,
					ExpectedHostName: availableHost.Name,
					ExpectedReason:   infrav1.AssociateBareMetalHostSuccessReason,
				},
			),
			Entry("Ignore hostWithUnhealthyAnnotation and pick availableHost, which lacks a ConsumerRef",
				testCaseChooseHost{
					Machine:          newMachine(machineName, infrastructureRef),
					Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{hostWithUnhealthyAnnotation, hostWithOtherConsRef, *availableHost}},
					M3Machine:        m3mconfig,
					ExpectedHostName: availableHost.Name,
					ExpectedReason:   infrav1.AssociateBareMetalHostSuccessReason,
				},
			),
			Entry("Ignore hostWithUnhealthyAnnotationDeprecated and pick availableHost, which lacks a ConsumerRef",
				testCaseChooseHost{
					Machine:          newMachine(machineName, infrastructureRef),
					Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{hostWithUnhealthyAnnotationDeprecated, hostWithOtherConsRef, *availableHost}},
					M3Machine:        m3mconfig,
					ExpectedHostName: availableHost.Name,
					ExpectedReason:   infrav1.AssociateBareMetalHostSuccessReason,
				},
			),
			Entry("Ignore hostWithPausedAnnotation and pick availableHost, which lacks a ConsumerRef",
				testCaseChooseHost{
					Machine:          newMachine(machineName, infrastructureRef),
					Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{hostWithPausedAnnotation, hostWithOtherConsRef, *availableHost}},
					M3Machine:        m3mconfig,
					ExpectedHostName: availableHost.Name,
					ExpectedReason:   infrav1.AssociateBareMetalHostSuccessReason,
				},
			),
			Entry("Pick hostWithConRef, which has a matching ConsumerRef", testCaseChooseHost{
				Machine:          newMachine(machineName, infrastructureRef2),
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{hostWithOtherConsRef, *availableHost, hostWithConRef}},
				M3Machine:        newMetal3Machine(metal3machineName, nil, m3mSecretStatus(), nil),
				ExpectedHostName: hostWithConRef.Name,
				ExpectedReason:   infrav1.AssociateBareMetalHostSuccessReason,
			}),
			Entry("Pick host with a legacy ConsumerRef without an API version", testCaseChooseHost{
				Machine: newMachine(machineName, infrastructureRef2),
				Hosts: func() *bmov1alpha1.BareMetalHostList {
					host := hostWithConRef.DeepCopy()
					host.Spec.ConsumerRef.APIVersion = ""
					return &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{*availableHost, *host}}
				}(),
				M3Machine:        newMetal3Machine(metal3machineName, nil, m3mSecretStatus(), nil),
				ExpectedHostName: hostWithConRef.Name,
				ExpectedReason:   infrav1.AssociateBareMetalHostSuccessReason,
			}),

			Entry("Two hosts already taken, third is in another namespace",
				testCaseChooseHost{
					Machine:          newMachine("machine2", infrastructureRef),
					Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{hostWithOtherConsRef, hostWithConRef, hostInOtherNS}},
					M3Machine:        m3mconfig,
					ExpectedHostName: "",
					ExpectedReason:   "",
				}),

			Entry("Choose hosts with a label, even without a label selector",
				testCaseChooseHost{
					Machine:          newMachine(machineName, infrastructureRef),
					Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{hostWithLabel}},
					M3Machine:        m3mconfig,
					ExpectedHostName: hostWithLabel.Name,
					ExpectedReason:   infrav1.AssociateBareMetalHostSuccessReason,
				},
			),
			Entry("Choose hosts with a nodeReuseLabelName set to CP, even without a label selector",
				testCaseChooseHost{
					Machine: &clusterv1.Machine{
						ObjectMeta: metav1.ObjectMeta{
							Name:      machineName,
							Namespace: namespaceName,

							OwnerReferences: []metav1.OwnerReference{
								{
									APIVersion: "controlplane.cluster.x-k8s.io/v1beta2",
									Name:       "test1",
									Kind:       "KubeadmControlPlane",
								},
							},
							Labels: map[string]string{
								clusterv1.MachineControlPlaneLabel: "cluster.x-k8s.io/control-plane",
							},
						},
						Spec: clusterv1.MachineSpec{
							InfrastructureRef: *infrastructureRef,
						},
					},
					Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{hostWithNodeReuseLabelSetToCP}},
					M3Machine:        m3mconfig,
					ExpectedHostName: hostWithNodeReuseLabelSetToCP.Name,
					ExpectedReason:   infrav1.AssociateBareMetalHostViaNodeReuseSuccessReason,
				},
			),
			Entry("Choose the host with the right label", testCaseChooseHost{
				Machine:          newMachine(machineName, infrastructureRef2),
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{hostWithLabel, *availableHost}},
				M3Machine:        m3mconfig2,
				ExpectedHostName: hostWithLabel.Name,
				ExpectedReason:   infrav1.AssociateBareMetalHostSuccessReason,
			}),
			Entry("No host that matches required label", testCaseChooseHost{
				Machine:          newMachine(machineName, infrastructureRef3),
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{*availableHost, hostWithLabel}},
				M3Machine:        m3mconfig3,
				ExpectedHostName: "",
				ExpectedReason:   "",
			}),
			Entry("Host that matches a matchExpression", testCaseChooseHost{
				Machine:          newMachine(machineName, infrastructureRef4),
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{*availableHost, hostWithLabel}},
				M3Machine:        m3mconfig4,
				ExpectedHostName: hostWithLabel.Name,
				ExpectedReason:   infrav1.AssociateBareMetalHostSuccessReason,
			}),
			Entry("No Host available that matches a matchExpression",
				testCaseChooseHost{
					Machine:          newMachine(machineName, infrastructureRef4),
					Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{*availableHost}},
					M3Machine:        m3mconfig4,
					ExpectedHostName: "",
					ExpectedReason:   "",
				},
			),
			Entry("No host chosen, invalid match expression", testCaseChooseHost{
				Machine:          newMachine(machineName, infrastructureRef5),
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{*availableHost, hostWithLabel, hostWithOtherConsRef}},
				M3Machine:        m3mconfig5,
				ExpectedHostName: "",
				ExpectedReason:   "",
				ExpectError:      true,
			}),
			Entry("Skip host with deletion timestamp and pick available host", testCaseChooseHost{
				Machine:          newMachine(machineName, infrastructureRef),
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{hostWithDeletionTimestamp, *availableHost}},
				M3Machine:        m3mconfig,
				ExpectedHostName: availableHost.Name,
				ExpectedReason:   infrav1.AssociateBareMetalHostSuccessReason,
			}),
			Entry("Choose a host in Failure Domain", testCaseChooseHost{
				Machine:          newMachine(machineName, infrastructureRef6),
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{*availableHost, hostWithLabel, hostWithOtherConsRef, hostWithFailureDomainLabel}},
				M3Machine:        m3mconfig6,
				ExpectedHostName: hostWithFailureDomainLabel.Name,
				ExpectedReason:   infrav1.AssociateBareMetalHostSuccessReason,
			}),
			Entry("Choose available host, when hosts in FailureDomain not available", testCaseChooseHost{
				Machine:          newMachine(machineName, infrastructureRef6),
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{*availableHost, hostWithOtherConsRef, hostWithNodeReuseLabelSetToCP}},
				M3Machine:        m3mconfig6,
				ExpectedHostName: availableHost.Name,
				ExpectedReason:   infrav1.AssociateBareMetalHostSuccessReason,
			}),
			Entry("No host chosen, when hosts in FailureDomain not available and fallback disabled", testCaseChooseHost{
				Machine:          newMachine(machineName, infrastructureRef6),
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{*availableHost, hostWithOtherConsRef, hostWithNodeReuseLabelSetToCP}},
				M3Machine:        m3mconfig6,
				ExpectedHostName: "",
				ExpectedReason:   "",
				FallbackDisabled: true,
			}),
			Entry("Choose a host in Failure Domain, when fallback disabled", testCaseChooseHost{
				Machine:          newMachine(machineName, infrastructureRef6),
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{*availableHost, hostWithLabel, hostWithOtherConsRef, hostWithFailureDomainLabel}},
				M3Machine:        m3mconfig6,
				ExpectedHostName: hostWithFailureDomainLabel.Name,
				ExpectedReason:   infrav1.AssociateBareMetalHostSuccessReason,
				FallbackDisabled: true,
			}),
			Entry("No host chosen, when hosts in FailureDomain not available, fallback enabled but machine has FD-mapped dataTemplate", testCaseChooseHost{
				Machine:             newMachine(machineName, infrastructureRef6),
				Hosts:               &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{*availableHost, hostWithOtherConsRef, hostWithNodeReuseLabelSetToCP}},
				M3Machine:           m3mconfig6,
				ExpectedHostName:    "",
				ExpectedReason:      "",
				FailureDomainMapped: true,
			}),
			Entry("Choose a host in Failure Domain, when machine has FD-mapped dataTemplate", testCaseChooseHost{
				Machine:             newMachine(machineName, infrastructureRef6),
				Hosts:               &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{*availableHost, hostWithLabel, hostWithOtherConsRef, hostWithFailureDomainLabel}},
				M3Machine:           m3mconfig6,
				ExpectedHostName:    hostWithFailureDomainLabel.Name,
				ExpectedReason:      infrav1.AssociateBareMetalHostSuccessReason,
				FailureDomainMapped: true,
			}),
			Entry("No host chosen, when NodeReuse host is not in Failure Domain and fallback disabled", testCaseChooseHost{
				Machine: &clusterv1.Machine{
					ObjectMeta: metav1.ObjectMeta{
						Name:      machineName,
						Namespace: namespaceName,
						OwnerReferences: []metav1.OwnerReference{
							{
								APIVersion: "controlplane.cluster.x-k8s.io/v1beta2",
								Name:       "test1",
								Kind:       "KubeadmControlPlane",
							},
						},
						Labels: map[string]string{
							clusterv1.MachineControlPlaneLabel: "cluster.x-k8s.io/control-plane",
						},
					},
					Spec: clusterv1.MachineSpec{
						InfrastructureRef: *infrastructureRef,
					},
				},
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{*availableHost, hostWithLabel, hostWithFailureDomainLabel, hostWithNodeReuseLabelSetToCP}},
				M3Machine:        m3mconfig6,
				ExpectedHostName: "",
				ExpectedReason:   "",
				FallbackDisabled: true,
			}),
			Entry("Choose NodeReuse host in Failure Domain even when a later NodeReuse host is outside it, fallback disabled", testCaseChooseHost{
				Machine: &clusterv1.Machine{
					ObjectMeta: metav1.ObjectMeta{
						Name:      machineName,
						Namespace: namespaceName,
						OwnerReferences: []metav1.OwnerReference{
							{
								APIVersion: "controlplane.cluster.x-k8s.io/v1beta2",
								Name:       "test1",
								Kind:       "KubeadmControlPlane",
							},
						},
						Labels: map[string]string{
							clusterv1.MachineControlPlaneLabel: "cluster.x-k8s.io/control-plane",
						},
					},
					Spec: clusterv1.MachineSpec{
						InfrastructureRef: *infrastructureRef,
					},
				},
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{*availableHost, hostWithNodeReuseLabelSetToCPinFailureDomain, hostWithNodeReuseLabelSetToCP}},
				M3Machine:        m3mconfig6,
				ExpectedHostName: hostWithNodeReuseLabelSetToCPinFailureDomain.Name,
				ExpectedReason:   infrav1.AssociateBareMetalHostViaNodeReuseSuccessReason,
				FallbackDisabled: true,
			}),
			Entry("Choose a host in Failure Domain, when NodeReuse is set", testCaseChooseHost{
				Machine: &clusterv1.Machine{
					ObjectMeta: metav1.ObjectMeta{
						Name:      machineName,
						Namespace: namespaceName,

						OwnerReferences: []metav1.OwnerReference{
							{
								APIVersion: "controlplane.cluster.x-k8s.io/v1beta2",
								Name:       "test1",
								Kind:       "KubeadmControlPlane",
							},
						},
						Labels: map[string]string{
							clusterv1.MachineControlPlaneLabel: "cluster.x-k8s.io/control-plane",
						},
					},
					Spec: clusterv1.MachineSpec{
						InfrastructureRef: *infrastructureRef,
					},
				},
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{*availableHost, hostWithLabel, hostWithFailureDomainLabel, hostWithNodeReuseLabelSetToCPinFailureDomain}},
				M3Machine:        m3mconfig6,
				ExpectedHostName: hostWithNodeReuseLabelSetToCPinFailureDomain.Name,
				ExpectedReason:   infrav1.AssociateBareMetalHostViaNodeReuseSuccessReason,
			}),
			Entry("Choose host is not in Failure Domain, when NodeReuse is set", testCaseChooseHost{
				Machine: &clusterv1.Machine{
					ObjectMeta: metav1.ObjectMeta{
						Name:      machineName,
						Namespace: namespaceName,

						OwnerReferences: []metav1.OwnerReference{
							{
								APIVersion: "controlplane.cluster.x-k8s.io/v1beta2",
								Name:       "test1",
								Kind:       "KubeadmControlPlane",
							},
						},
						Labels: map[string]string{
							clusterv1.MachineControlPlaneLabel: "cluster.x-k8s.io/control-plane",
						},
					},
					Spec: clusterv1.MachineSpec{
						InfrastructureRef: *infrastructureRef,
					},
				},
				Hosts:            &bmov1alpha1.BareMetalHostList{Items: []bmov1alpha1.BareMetalHost{*availableHost, hostWithLabel, hostWithFailureDomainLabel, hostWithNodeReuseLabelSetToCP}},
				M3Machine:        m3mconfig6,
				ExpectedHostName: hostWithNodeReuseLabelSetToCP.Name,
				ExpectedReason:   infrav1.AssociateBareMetalHostViaNodeReuseSuccessReason,
			}),
		)
	})

	type testCaseSetPauseAnnotation struct {
		M3Machine             *infrav1.Metal3Machine
		Host                  *bmov1alpha1.BareMetalHost
		ExpectPausePresent    bool
		ExpectStatusPresent   bool
		ExpectBlockMoveAbsent bool
		ExpectError           bool
	}

	DescribeTable("Test Set BMH Pause Annotation",
		func(tc testCaseSetPauseAnnotation) {
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(
				tc.Host,
				tc.M3Machine).Build()

			machineMgr, err := NewMachineManager(fakeClient, nil, nil, nil, tc.M3Machine, logr.Discard())
			Expect(err).NotTo(HaveOccurred())

			err = machineMgr.SetPauseAnnotation(context.TODO())
			if tc.ExpectError {
				Expect(err).To(HaveOccurred())
			} else {
				Expect(err).NotTo(HaveOccurred())
			}

			savedHost := bmov1alpha1.BareMetalHost{}
			err = fakeClient.Get(context.TODO(),
				client.ObjectKey{
					Name:      tc.Host.Name,
					Namespace: tc.Host.Namespace,
				},
				&savedHost,
			)
			Expect(err).NotTo(HaveOccurred())
			_, pausePresent := savedHost.Annotations[bmov1alpha1.PausedAnnotation]
			if tc.ExpectPausePresent {
				Expect(pausePresent).To(BeTrue())
			} else {
				Expect(pausePresent).To(BeFalse())
			}
			status, statusPresent := savedHost.Annotations[bmov1alpha1.StatusAnnotation]
			if tc.ExpectStatusPresent {
				Expect(statusPresent).To(BeTrue())
				annotation, err := json.Marshal(&tc.Host.Status)
				Expect(err).ToNot(HaveOccurred())
				// (Note) manager code marshals the inspection data stored in annotation,
				// which causes alphabetically reordering of keys. Since we are marshaling
				// only the annotation, the status value here doesn't match the marshaled
				// annotation data, because it wasn't re-ordered by the JSON marshaller.
				// That's why we are marshaling status data as well so that its fields are
				// also alphabetically reordered to match the annotation keys style..
				obj := map[string]any{}
				err = json.Unmarshal(annotation, &obj)
				Expect(err).ToNot(HaveOccurred())
				annotation, _ = json.Marshal(obj)
				Expect(status).To(Equal(string(annotation)))
			} else {
				Expect(statusPresent).To(BeFalse())
			}
			if tc.ExpectBlockMoveAbsent {
				_, blockMovePresent := savedHost.Annotations[BlockMoveAnnotation]
				Expect(blockMovePresent).To(BeFalse(), "block-move annotation should be removed after SetPauseAnnotation")
			}
		},
		Entry("Set BMH Pause Annotation, with valid CAPM3 Paused annotations, already paused", testCaseSetPauseAnnotation{
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: *bmhObjectMetaWithValidCAPM3PausedAnnotations(),
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       metal3machineName,
						Namespace:  namespaceName,
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				m3mObjectMetaWithValidAnnotations()),
			ExpectPausePresent:    true,
			ExpectBlockMoveAbsent: true,
			ExpectError:           false,
		}),
		Entry("Set BMH Pause Annotation, with valid Paused annotations, Empty Key, already paused", testCaseSetPauseAnnotation{
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: *bmhObjectMetaWithValidEmptyPausedAnnotations(),
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       metal3machineName,
						Namespace:  namespaceName,
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				m3mObjectMetaWithValidAnnotations()),
			ExpectPausePresent:    true,
			ExpectBlockMoveAbsent: true,
			ExpectError:           false,
		}),
		Entry("Set BMH Pause Annotation, already paused with stale block-move", testCaseSetPauseAnnotation{
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Name:            baremetalhostName,
					Namespace:       namespaceName,
					OwnerReferences: []metav1.OwnerReference{},
					Labels: map[string]string{
						clusterv1.ClusterNameLabel: clusterName,
					},
					Annotations: map[string]string{
						bmov1alpha1.PausedAnnotation: PausedAnnotationKey,
						BlockMoveAnnotation:          "",
					},
				},
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       metal3machineName,
						Namespace:  namespaceName,
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				m3mObjectMetaWithValidAnnotations()),
			ExpectPausePresent:    true,
			ExpectBlockMoveAbsent: true,
			ExpectError:           false,
		}),
		Entry("Set BMH Pause Annotation, with no Paused annotations", testCaseSetPauseAnnotation{
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: *bmhObjectMetaEmptyAnnotations(),
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       metal3machineName,
						Namespace:  namespaceName,
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
				Status: bmov1alpha1.BareMetalHostStatus{
					OperationalStatus: "OK",
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				m3mObjectMetaWithValidAnnotations()),
			ExpectPausePresent:    true,
			ExpectStatusPresent:   true,
			ExpectBlockMoveAbsent: true,
			ExpectError:           false,
		}),
		Entry("Set BMH Pause Annotation, with block-move pre-set by EnsureBlockMoveAnnotation", testCaseSetPauseAnnotation{
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Name:            baremetalhostName,
					Namespace:       namespaceName,
					OwnerReferences: []metav1.OwnerReference{},
					Annotations: map[string]string{
						BlockMoveAnnotation: "",
					},
				},
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       metal3machineName,
						Namespace:  namespaceName,
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
				Status: bmov1alpha1.BareMetalHostStatus{
					OperationalStatus: "OK",
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				m3mObjectMetaWithValidAnnotations()),
			ExpectPausePresent:    true,
			ExpectStatusPresent:   true,
			ExpectBlockMoveAbsent: true,
			ExpectError:           false,
		}),
	)

	type testCaseEnsureBlockMoveAnnotation struct {
		M3Machine              *infrav1.Metal3Machine
		Host                   *bmov1alpha1.BareMetalHost
		ExpectBlockMovePresent bool
		ExpectError            bool
	}

	DescribeTable("Test EnsureBlockMoveAnnotation",
		func(tc testCaseEnsureBlockMoveAnnotation) {
			objects := []client.Object{tc.M3Machine}
			if tc.Host != nil {
				objects = append(objects, tc.Host)
			}
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(
				objects...).Build()

			machineMgr, err := NewMachineManager(fakeClient, nil, nil, nil, tc.M3Machine, logr.Discard())
			Expect(err).NotTo(HaveOccurred())

			err = machineMgr.EnsureBlockMoveAnnotation(context.TODO())
			if tc.ExpectError {
				Expect(err).To(HaveOccurred())
				return
			}
			Expect(err).NotTo(HaveOccurred())

			if tc.Host == nil {
				return
			}

			savedHost := bmov1alpha1.BareMetalHost{}
			err = fakeClient.Get(context.TODO(),
				client.ObjectKey{
					Name:      tc.Host.Name,
					Namespace: tc.Host.Namespace,
				},
				&savedHost,
			)
			Expect(err).NotTo(HaveOccurred())
			_, blockMovePresent := savedHost.Annotations[BlockMoveAnnotation]
			if tc.ExpectBlockMovePresent {
				Expect(blockMovePresent).To(BeTrue())
			} else {
				Expect(blockMovePresent).To(BeFalse())
			}
		},
		Entry("No associated BMH found (host is nil)", testCaseEnsureBlockMoveAnnotation{
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				&metav1.ObjectMeta{
					Name:      metal3machineName,
					Namespace: namespaceName,
					Annotations: map[string]string{
						HostAnnotation: namespaceName + "/nonexistent-bmh",
					},
				}),
			Host:                   nil,
			ExpectBlockMovePresent: false,
			ExpectError:            false,
		}),
		Entry("BMH has no ConsumerRef", testCaseEnsureBlockMoveAnnotation{
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				m3mObjectMetaWithValidAnnotations()),
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: *bmhObjectMetaEmptyAnnotations(),
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: nil,
				},
			},
			ExpectBlockMovePresent: false,
			ExpectError:            false,
		}),
		Entry("ConsumerRef does not match Metal3Machine", testCaseEnsureBlockMoveAnnotation{
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				m3mObjectMetaWithValidAnnotations()),
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: *bmhObjectMetaEmptyAnnotations(),
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       "someothermachine",
						Namespace:  namespaceName,
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
			},
			ExpectBlockMovePresent: false,
			ExpectError:            false,
		}),
		Entry("Block-move annotation already present", testCaseEnsureBlockMoveAnnotation{
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				m3mObjectMetaWithValidAnnotations()),
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Name:            baremetalhostName,
					Namespace:       namespaceName,
					OwnerReferences: []metav1.OwnerReference{},
					Annotations: map[string]string{
						BlockMoveAnnotation: "",
					},
				},
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       metal3machineName,
						Namespace:  namespaceName,
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
			},
			ExpectBlockMovePresent: true,
			ExpectError:            false,
		}),
		Entry("BMH already has pause annotation, block-move not re-set", testCaseEnsureBlockMoveAnnotation{
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				m3mObjectMetaWithValidAnnotations()),
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Name:            baremetalhostName,
					Namespace:       namespaceName,
					OwnerReferences: []metav1.OwnerReference{},
					Annotations: map[string]string{
						bmov1alpha1.PausedAnnotation: PausedAnnotationKey,
					},
				},
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       metal3machineName,
						Namespace:  namespaceName,
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
			},
			ExpectBlockMovePresent: false,
			ExpectError:            false,
		}),
		Entry("Happy path - block-move annotation added to unpaused associated BMH", testCaseEnsureBlockMoveAnnotation{
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				m3mObjectMetaWithValidAnnotations()),
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: *bmhObjectMetaEmptyAnnotations(),
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       metal3machineName,
						Namespace:  namespaceName,
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
			},
			ExpectBlockMovePresent: true,
			ExpectError:            false,
		}),
		Entry("BMH annotations map is nil - block-move annotation added", testCaseEnsureBlockMoveAnnotation{
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				m3mObjectMetaWithValidAnnotations()),
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: *bmhObjectMetaNoAnnotations(),
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       metal3machineName,
						Namespace:  namespaceName,
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
			},
			ExpectBlockMovePresent: true,
			ExpectError:            false,
		}),
		Entry("getHost returns error from invalid HostAnnotation value", testCaseEnsureBlockMoveAnnotation{
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				&metav1.ObjectMeta{
					Name:      metal3machineName,
					Namespace: namespaceName,
					Annotations: map[string]string{
						HostAnnotation: "ns/extra/slashes",
					},
				}),
			Host:                   nil,
			ExpectBlockMovePresent: false,
			ExpectError:            true,
		}),
	)

	type testCaseConvertOwnerRef struct {
		OwnerRefs           []metav1.OwnerReference
		ConsumerRef         *corev1.ObjectReference
		ExpectOwnerRefs     []metav1.OwnerReference
		ExpectConsumerRefTo string
	}

	DescribeTable("Test ConvertOwnerRefToConsumerRef",
		func(tc testCaseConvertOwnerRef) {
			m3m := newMetal3Machine(metal3machineName, m3mSpec(), nil, m3mObjectMetaWithValidAnnotations())
			host := &bmov1alpha1.BareMetalHost{
				ObjectMeta: *bmhObjectMetaEmptyAnnotations(),
				Spec:       bmov1alpha1.BareMetalHostSpec{ConsumerRef: tc.ConsumerRef},
			}
			host.OwnerReferences = tc.OwnerRefs
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(m3m, host).Build()

			machineMgr, err := NewMachineManager(fakeClient, nil, nil, nil, m3m, logr.Discard())
			Expect(err).NotTo(HaveOccurred())
			Expect(machineMgr.ConvertOwnerRefToConsumerRef(context.TODO())).To(Succeed())

			saved := bmov1alpha1.BareMetalHost{}
			Expect(fakeClient.Get(context.TODO(),
				client.ObjectKey{Name: host.Name, Namespace: host.Namespace}, &saved)).To(Succeed())
			Expect(saved.OwnerReferences).To(Equal(tc.ExpectOwnerRefs))
			if tc.ExpectConsumerRefTo == "" {
				Expect(saved.Spec.ConsumerRef).To(BeNil())
			} else {
				Expect(saved.Spec.ConsumerRef).NotTo(BeNil())
				Expect(saved.Spec.ConsumerRef.Name).To(Equal(tc.ExpectConsumerRefTo))
			}
		},
		Entry("v1beta1 owner ref is replaced by a consumer ref", testCaseConvertOwnerRef{
			OwnerRefs: []metav1.OwnerReference{
				{APIVersion: "infrastructure.cluster.x-k8s.io/v1beta1", Kind: metal3MachineKind, Name: metal3machineName},
				{APIVersion: "v1", Kind: "ConfigMap", Name: metal3machineName},
			},
			ExpectOwnerRefs:     []metav1.OwnerReference{{APIVersion: "v1", Kind: "ConfigMap", Name: metal3machineName}},
			ExpectConsumerRefTo: metal3machineName,
		}),
		Entry("existing consumer ref is kept", testCaseConvertOwnerRef{
			OwnerRefs: []metav1.OwnerReference{
				{APIVersion: infrav1.GroupVersion.String(), Kind: metal3MachineKind, Name: metal3machineName},
			},
			ConsumerRef: &corev1.ObjectReference{
				Name: "someothermachine", Namespace: namespaceName,
				Kind: metal3MachineKind, APIVersion: infrav1.GroupVersion.String(),
			},
			ExpectOwnerRefs:     nil,
			ExpectConsumerRefTo: "someothermachine",
		}),
		Entry("owner ref of another machine is untouched", testCaseConvertOwnerRef{
			OwnerRefs: []metav1.OwnerReference{
				{APIVersion: infrav1.GroupVersion.String(), Kind: metal3MachineKind, Name: "someothermachine"},
			},
			ExpectOwnerRefs: []metav1.OwnerReference{
				{APIVersion: infrav1.GroupVersion.String(), Kind: metal3MachineKind, Name: "someothermachine"},
			},
		}),
		Entry("owner ref is removed when the host is consumed by this machine", testCaseConvertOwnerRef{
			OwnerRefs: []metav1.OwnerReference{
				{APIVersion: infrav1.GroupVersion.String(), Kind: metal3MachineKind, Name: metal3machineName},
			},
			ConsumerRef:         consumerRef(),
			ExpectOwnerRefs:     nil,
			ExpectConsumerRefTo: metal3machineName,
		}),
		Entry("only this machine's owner ref is removed when consumed by a non-CAPM3 object", testCaseConvertOwnerRef{
			OwnerRefs: []metav1.OwnerReference{
				{APIVersion: "v1", Kind: "ConfigMap", Name: "some-configmap"},
				{APIVersion: infrav1.GroupVersion.String(), Kind: metal3MachineKind, Name: metal3machineName},
				{APIVersion: "apps/v1", Kind: "Deployment", Name: "some-deployment"},
			},
			ConsumerRef: &corev1.ObjectReference{
				Name: "some-job", Namespace: namespaceName, Kind: "Job", APIVersion: "batch/v1",
			},
			ExpectOwnerRefs: []metav1.OwnerReference{
				{APIVersion: "v1", Kind: "ConfigMap", Name: "some-configmap"},
				{APIVersion: "apps/v1", Kind: "Deployment", Name: "some-deployment"},
			},
			ExpectConsumerRefTo: "some-job",
		}),
	)

	type testCaseDeleteOwnerRef struct {
		OwnerRefs       []metav1.OwnerReference
		ConsumerRef     *corev1.ObjectReference
		ExpectOwnerRefs []metav1.OwnerReference
		ExpectRequeue   bool
	}

	DescribeTable("Test Delete removes stale owner ref",
		func(tc testCaseDeleteOwnerRef) {
			m3m := newMetal3Machine(metal3machineName, m3mSpec(), nil, m3mObjectMetaWithValidAnnotations())
			host := &bmov1alpha1.BareMetalHost{
				ObjectMeta: *bmhObjectMetaEmptyAnnotations(),
				Spec:       bmov1alpha1.BareMetalHostSpec{ConsumerRef: tc.ConsumerRef},
			}
			host.OwnerReferences = tc.OwnerRefs
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(m3m, host).Build()

			machineMgr, err := NewMachineManager(fakeClient, nil, nil, newMachine(machineName, nil), m3m, logr.Discard())
			Expect(err).NotTo(HaveOccurred())
			err = machineMgr.Delete(context.TODO())
			if tc.ExpectRequeue {
				Expect(err).To(BeAssignableToTypeOf(ReconcileError{}))
			} else {
				Expect(err).NotTo(HaveOccurred())
			}

			saved := bmov1alpha1.BareMetalHost{}
			Expect(fakeClient.Get(context.TODO(),
				client.ObjectKey{Name: host.Name, Namespace: host.Namespace}, &saved)).To(Succeed())
			if tc.ExpectOwnerRefs == nil {
				Expect(saved.OwnerReferences).To(BeEmpty())
			} else {
				Expect(saved.OwnerReferences).To(Equal(tc.ExpectOwnerRefs))
			}
			Expect(saved.Spec.ConsumerRef).To(Equal(tc.ConsumerRef))
		},
		Entry("host without consumer ref", testCaseDeleteOwnerRef{
			OwnerRefs: []metav1.OwnerReference{
				{APIVersion: "infrastructure.cluster.x-k8s.io/v1beta1", Kind: metal3MachineKind, Name: metal3machineName},
			},
		}),
		Entry("host consumed by another machine", testCaseDeleteOwnerRef{
			OwnerRefs: []metav1.OwnerReference{
				{APIVersion: "infrastructure.cluster.x-k8s.io/v1beta1", Kind: metal3MachineKind, Name: metal3machineName},
			},
			ConsumerRef: &corev1.ObjectReference{
				Name: "someothermachine", Namespace: namespaceName,
				Kind: metal3MachineKind, APIVersion: infrav1.GroupVersion.String(),
			},
		}),
		Entry("host consumed by this machine is patched in the first pass", testCaseDeleteOwnerRef{
			OwnerRefs: []metav1.OwnerReference{
				{APIVersion: infrav1.GroupVersion.String(), Kind: metal3MachineKind, Name: metal3machineName},
			},
			ConsumerRef:   consumerRef(),
			ExpectRequeue: true,
		}),
		Entry("only this machine's owner ref is removed when consumed by a non-CAPM3 object", testCaseDeleteOwnerRef{
			OwnerRefs: []metav1.OwnerReference{
				{APIVersion: "v1", Kind: "ConfigMap", Name: "some-configmap"},
				{APIVersion: infrav1.GroupVersion.String(), Kind: metal3MachineKind, Name: metal3machineName},
				{APIVersion: "apps/v1", Kind: "Deployment", Name: "some-deployment"},
			},
			ConsumerRef: &corev1.ObjectReference{
				Name: "some-job", Namespace: namespaceName, Kind: "Job", APIVersion: "batch/v1",
			},
			ExpectOwnerRefs: []metav1.OwnerReference{
				{APIVersion: "v1", Kind: "ConfigMap", Name: "some-configmap"},
				{APIVersion: "apps/v1", Kind: "Deployment", Name: "some-deployment"},
			},
		}),
	)

	It("SetPauseAnnotation removes block-move annotation after pausing BMH", func() {
		host := &bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:            baremetalhostName,
				Namespace:       namespaceName,
				OwnerReferences: []metav1.OwnerReference{},
				Labels: map[string]string{
					clusterv1.ClusterNameLabel: clusterName,
				},
				Annotations: map[string]string{
					BlockMoveAnnotation: "",
				},
			},
			Spec: bmov1alpha1.BareMetalHostSpec{
				ConsumerRef: &corev1.ObjectReference{
					Name:       metal3machineName,
					Namespace:  namespaceName,
					Kind:       metal3MachineKind,
					APIVersion: infrav1.GroupVersion.String(),
				},
			},
		}
		m3Machine := newMetal3Machine(metal3machineName, m3mSpec(), nil,
			m3mObjectMetaWithValidAnnotations())

		fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(
			host, m3Machine).Build()

		machineMgr, err := NewMachineManager(fakeClient, nil, nil, nil, m3Machine, logr.Discard())
		Expect(err).NotTo(HaveOccurred())

		err = machineMgr.SetPauseAnnotation(context.TODO())
		Expect(err).NotTo(HaveOccurred())

		savedHost := bmov1alpha1.BareMetalHost{}
		err = fakeClient.Get(context.TODO(),
			client.ObjectKey{
				Name:      baremetalhostName,
				Namespace: namespaceName,
			},
			&savedHost,
		)
		Expect(err).NotTo(HaveOccurred())

		// Pause annotation should be present
		_, pausePresent := savedHost.Annotations[bmov1alpha1.PausedAnnotation]
		Expect(pausePresent).To(BeTrue())

		// Block-move annotation should have been removed
		_, blockMovePresent := savedHost.Annotations[BlockMoveAnnotation]
		Expect(blockMovePresent).To(BeFalse())
	})

	It("SetPauseAnnotation with nil annotations adds block-move, pauses, then removes block-move", func() {
		host := &bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:            baremetalhostName,
				Namespace:       namespaceName,
				OwnerReferences: []metav1.OwnerReference{},
				Labels: map[string]string{
					clusterv1.ClusterNameLabel: clusterName,
				},
				// No Annotations field — nil map
			},
			Spec: bmov1alpha1.BareMetalHostSpec{
				ConsumerRef: &corev1.ObjectReference{
					Name:       metal3machineName,
					Namespace:  namespaceName,
					Kind:       metal3MachineKind,
					APIVersion: infrav1.GroupVersion.String(),
				},
			},
			Status: bmov1alpha1.BareMetalHostStatus{
				OperationalStatus: "OK",
			},
		}
		m3Machine := newMetal3Machine(metal3machineName, m3mSpec(), nil,
			m3mObjectMetaWithValidAnnotations())

		fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(
			host, m3Machine).Build()

		machineMgr, err := NewMachineManager(fakeClient, nil, nil, nil, m3Machine, logr.Discard())
		Expect(err).NotTo(HaveOccurred())

		err = machineMgr.SetPauseAnnotation(context.TODO())
		Expect(err).NotTo(HaveOccurred())

		savedHost := bmov1alpha1.BareMetalHost{}
		err = fakeClient.Get(context.TODO(),
			client.ObjectKey{
				Name:      baremetalhostName,
				Namespace: namespaceName,
			},
			&savedHost,
		)
		Expect(err).NotTo(HaveOccurred())

		// Pause annotation should be present
		_, pausePresent := savedHost.Annotations[bmov1alpha1.PausedAnnotation]
		Expect(pausePresent).To(BeTrue())

		// Status annotation should be present
		_, statusPresent := savedHost.Annotations[bmov1alpha1.StatusAnnotation]
		Expect(statusPresent).To(BeTrue())

		// Block-move annotation should have been removed after pause completed
		_, blockMovePresent := savedHost.Annotations[BlockMoveAnnotation]
		Expect(blockMovePresent).To(BeFalse())
	})

	It("SetPauseAnnotation removes stale block-move from already-paused BMH", func() {
		host := &bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:            baremetalhostName,
				Namespace:       namespaceName,
				OwnerReferences: []metav1.OwnerReference{},
				Labels: map[string]string{
					clusterv1.ClusterNameLabel: clusterName,
				},
				Annotations: map[string]string{
					bmov1alpha1.PausedAnnotation: PausedAnnotationKey,
					BlockMoveAnnotation:          "",
				},
			},
			Spec: bmov1alpha1.BareMetalHostSpec{
				ConsumerRef: &corev1.ObjectReference{
					Name:       metal3machineName,
					Namespace:  namespaceName,
					Kind:       metal3MachineKind,
					APIVersion: infrav1.GroupVersion.String(),
				},
			},
		}
		m3Machine := newMetal3Machine(metal3machineName, m3mSpec(), nil,
			m3mObjectMetaWithValidAnnotations())

		fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(
			host, m3Machine).Build()

		machineMgr, err := NewMachineManager(fakeClient, nil, nil, nil, m3Machine, logr.Discard())
		Expect(err).NotTo(HaveOccurred())

		err = machineMgr.SetPauseAnnotation(context.TODO())
		Expect(err).NotTo(HaveOccurred())

		savedHost := bmov1alpha1.BareMetalHost{}
		err = fakeClient.Get(context.TODO(),
			client.ObjectKey{
				Name:      baremetalhostName,
				Namespace: namespaceName,
			},
			&savedHost,
		)
		Expect(err).NotTo(HaveOccurred())

		// Pause annotation should still be present
		_, pausePresent := savedHost.Annotations[bmov1alpha1.PausedAnnotation]
		Expect(pausePresent).To(BeTrue())

		// Stale block-move annotation should have been removed
		_, blockMovePresent := savedHost.Annotations[BlockMoveAnnotation]
		Expect(blockMovePresent).To(BeFalse())
	})

	It("SetPauseAnnotation returns error when block-move patch fails", func() {
		host := &bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:            baremetalhostName,
				Namespace:       namespaceName,
				OwnerReferences: []metav1.OwnerReference{},
				Labels: map[string]string{
					clusterv1.ClusterNameLabel: clusterName,
				},
				Annotations: map[string]string{},
			},
			Spec: bmov1alpha1.BareMetalHostSpec{
				ConsumerRef: &corev1.ObjectReference{
					Name:       metal3machineName,
					Namespace:  namespaceName,
					Kind:       metal3MachineKind,
					APIVersion: infrav1.GroupVersion.String(),
				},
			},
		}
		m3Machine := newMetal3Machine(metal3machineName, m3mSpec(), nil,
			m3mObjectMetaWithValidAnnotations())

		// Use an interceptor to simulate a patch failure when block-move is being set
		fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(
			host, m3Machine).WithInterceptorFuncs(interceptor.Funcs{
			Patch: func(ctx context.Context, client client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				if bmh, ok := obj.(*bmov1alpha1.BareMetalHost); ok {
					if _, hasBlockMove := bmh.Annotations[BlockMoveAnnotation]; hasBlockMove {
						// Fail on the first patch that sets block-move
						if _, hasPause := bmh.Annotations[bmov1alpha1.PausedAnnotation]; !hasPause {
							return errors.New("simulated patch failure")
						}
					}
				}
				return client.Patch(ctx, obj, patch, opts...)
			},
		}).Build()

		machineMgr, err := NewMachineManager(fakeClient, nil, nil, nil, m3Machine, logr.Discard())
		Expect(err).NotTo(HaveOccurred())

		err = machineMgr.SetPauseAnnotation(context.TODO())
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("failed to set block-move annotation"))
	})

	It("SetPauseAnnotation returns error when block-move removal patch fails", func() {
		host := &bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:            baremetalhostName,
				Namespace:       namespaceName,
				OwnerReferences: []metav1.OwnerReference{},
				Labels: map[string]string{
					clusterv1.ClusterNameLabel: clusterName,
				},
				Annotations: map[string]string{},
			},
			Spec: bmov1alpha1.BareMetalHostSpec{
				ConsumerRef: &corev1.ObjectReference{
					Name:       metal3machineName,
					Namespace:  namespaceName,
					Kind:       metal3MachineKind,
					APIVersion: infrav1.GroupVersion.String(),
				},
			},
			Status: bmov1alpha1.BareMetalHostStatus{
				OperationalStatus: "OK",
			},
		}
		m3Machine := newMetal3Machine(metal3machineName, m3mSpec(), nil,
			m3mObjectMetaWithValidAnnotations())

		// Track patch calls — fail only on the final patch that removes block-move
		patchCount := 0
		fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(
			host, m3Machine).WithInterceptorFuncs(interceptor.Funcs{
			Patch: func(ctx context.Context, client client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				if _, ok := obj.(*bmov1alpha1.BareMetalHost); ok {
					patchCount++
					// The 3rd patch is the block-move removal (1st = set block-move, 2nd = set pause+status)
					if patchCount == 3 {
						return errors.New("simulated removal patch failure")
					}
				}
				return client.Patch(ctx, obj, patch, opts...)
			},
		}).Build()

		machineMgr, err := NewMachineManager(fakeClient, nil, nil, nil, m3Machine, logr.Discard())
		Expect(err).NotTo(HaveOccurred())

		err = machineMgr.SetPauseAnnotation(context.TODO())
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("failed to remove block-move annotation"))
	})

	It("SetPauseAnnotation returns error when host disappears after block-move patch", func() {
		host := &bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:            baremetalhostName,
				Namespace:       namespaceName,
				OwnerReferences: []metav1.OwnerReference{},
				Labels: map[string]string{
					clusterv1.ClusterNameLabel: clusterName,
				},
				Annotations: map[string]string{},
			},
			Spec: bmov1alpha1.BareMetalHostSpec{
				ConsumerRef: &corev1.ObjectReference{
					Name:       metal3machineName,
					Namespace:  namespaceName,
					Kind:       metal3MachineKind,
					APIVersion: infrav1.GroupVersion.String(),
				},
			},
		}
		m3Machine := newMetal3Machine(metal3machineName, m3mSpec(), nil,
			m3mObjectMetaWithValidAnnotations())

		// After the first patch (set block-move), delete the host so that
		// the re-fetch in getHost returns nil.
		patchCount := 0
		fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(
			host, m3Machine).WithInterceptorFuncs(interceptor.Funcs{
			Patch: func(ctx context.Context, client client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				if _, ok := obj.(*bmov1alpha1.BareMetalHost); ok {
					patchCount++
					if patchCount == 1 {
						// Let the first patch succeed, then delete the host
						if err := client.Patch(ctx, obj, patch, opts...); err != nil {
							return err
						}
						return client.Delete(ctx, obj)
					}
				}
				return client.Patch(ctx, obj, patch, opts...)
			},
		}).Build()

		machineMgr, err := NewMachineManager(fakeClient, nil, nil, nil, m3Machine, logr.Discard())
		Expect(err).NotTo(HaveOccurred())

		err = machineMgr.SetPauseAnnotation(context.TODO())
		Expect(err).To(HaveOccurred())
	})

	type testCaseRemovePauseAnnotation struct {
		Cluster       *clusterv1.Cluster
		M3Machine     *infrav1.Metal3Machine
		Host          *bmov1alpha1.BareMetalHost
		ExpectPresent bool
		ExpectError   bool
	}

	DescribeTable("Test Remove BMH Pause Annotation",
		func(tc testCaseRemovePauseAnnotation) {
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(
				tc.Host,
				tc.M3Machine,
				tc.Cluster).Build()
			machineMgr, err := NewMachineManager(fakeClient,
				tc.Cluster,
				nil,
				nil,
				tc.M3Machine,
				logr.Discard())

			Expect(err).NotTo(HaveOccurred())

			err = machineMgr.RemovePauseAnnotation(context.TODO())
			if tc.ExpectError {
				Expect(err).To(HaveOccurred())
			} else {
				Expect(err).NotTo(HaveOccurred())
			}

			savedHost := bmov1alpha1.BareMetalHost{}
			err = fakeClient.Get(context.TODO(),
				client.ObjectKey{
					Name:      tc.Host.Name,
					Namespace: tc.Host.Namespace,
				},
				&savedHost,
			)
			Expect(err).NotTo(HaveOccurred())
			if tc.ExpectPresent {
				Expect(savedHost.Annotations[bmov1alpha1.PausedAnnotation]).NotTo(BeNil())
			} else {
				Expect(savedHost.Annotations).To(BeNil())
			}
		},
		Entry("Remove BMH Pause Annotation, with valid CAPM3 Paused annotations", testCaseRemovePauseAnnotation{
			Cluster: newCluster(clusterName),
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: *bmhObjectMetaWithValidCAPM3PausedAnnotations(),
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       metal3machineName,
						Namespace:  namespaceName,
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				m3mObjectMetaWithValidAnnotations()),
			ExpectPresent: false,
			ExpectError:   false,
		}),
		Entry("Do not Remove Annotation, with valid Paused annotations, Empty Key", testCaseRemovePauseAnnotation{
			Cluster: newCluster(clusterName),
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: *bmhObjectMetaWithValidEmptyPausedAnnotations(),
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       metal3machineName,
						Namespace:  namespaceName,
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				m3mObjectMetaWithValidAnnotations()),
			ExpectPresent: true,
			ExpectError:   false,
		}),
		Entry("No Annotation, Should Not Error", testCaseRemovePauseAnnotation{
			Cluster: newCluster(clusterName),
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: *bmhObjectMetaNoAnnotations(),
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       metal3machineName,
						Namespace:  namespaceName,
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
				m3mObjectMetaWithValidAnnotations()),
			ExpectPresent: false,
			ExpectError:   false,
		}),
	)

	DescribeTable("Pause annotations respect host ownership",
		func(ref *corev1.ObjectReference, annotations map[string]string, remove, expectChange bool) {
			host := &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Name:        baremetalhostName,
					Namespace:   namespaceName,
					Labels:      map[string]string{clusterv1.ClusterNameLabel: clusterName},
					Annotations: annotations,
				},
				Spec: bmov1alpha1.BareMetalHostSpec{ConsumerRef: ref},
			}
			machine := newMetal3Machine(metal3machineName, nil, nil, m3mObjectMetaWithValidAnnotations())
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(host, machine).Build()
			manager, err := NewMachineManager(fakeClient, newCluster(clusterName), nil, nil, machine, logr.Discard())
			Expect(err).NotTo(HaveOccurred())
			before := &bmov1alpha1.BareMetalHost{}
			Expect(fakeClient.Get(context.TODO(), client.ObjectKeyFromObject(host), before)).To(Succeed())

			if remove {
				err = manager.RemovePauseAnnotation(context.TODO())
			} else {
				err = manager.SetPauseAnnotation(context.TODO())
			}
			Expect(err).NotTo(HaveOccurred())
			savedHost := &bmov1alpha1.BareMetalHost{}
			Expect(fakeClient.Get(context.TODO(), client.ObjectKeyFromObject(host), savedHost)).To(Succeed())
			if expectChange {
				_, paused := savedHost.Annotations[bmov1alpha1.PausedAnnotation]
				Expect(paused).To(Equal(!remove))
			} else {
				Expect(savedHost).To(Equal(before))
			}
		},
		Entry("does not pause a foreign host", consumerRefSome(), nil, false, false),
		Entry("does not pause a host with a foreign API group", func() *corev1.ObjectReference {
			ref := consumerRef()
			ref.APIVersion = "foreign.example/v1"
			return ref
		}(), nil, false, false),
		Entry("does not pause an unclaimed host", nil, nil, false, false),
		Entry("does not alter block-move on an already paused foreign host", consumerRefSome(),
			map[string]string{bmov1alpha1.PausedAnnotation: PausedAnnotationKey, BlockMoveAnnotation: ""}, false, false),
		Entry("does not unpause a foreign host even with the same cluster label", consumerRefSome(),
			map[string]string{bmov1alpha1.PausedAnnotation: PausedAnnotationKey}, true, false),
		Entry("does not unpause an unclaimed host", nil,
			map[string]string{bmov1alpha1.PausedAnnotation: PausedAnnotationKey}, true, false),
		Entry("pauses a legacy owned host", func() *corev1.ObjectReference {
			ref := consumerRef()
			ref.APIVersion = ""
			return ref
		}(), nil, false, true),
		Entry("unpauses a legacy owned host", func() *corev1.ObjectReference {
			ref := consumerRef()
			ref.APIVersion = ""
			return ref
		}(), map[string]string{bmov1alpha1.PausedAnnotation: PausedAnnotationKey}, true, true),
	)

	DescribeTable("Pause annotations reject concurrent host claims",
		func(remove bool, claimOnPatch int) {
			annotations := map[string]string{}
			if remove {
				annotations[bmov1alpha1.PausedAnnotation] = PausedAnnotationKey
			}
			host := &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Name:        baremetalhostName,
					Namespace:   namespaceName,
					Labels:      map[string]string{clusterv1.ClusterNameLabel: clusterName},
					Annotations: annotations,
				},
				Spec: bmov1alpha1.BareMetalHostSpec{ConsumerRef: consumerRef()},
			}
			machine := newMetal3Machine(metal3machineName, nil, nil, m3mObjectMetaWithValidAnnotations())
			patchCount := 0
			var claimedHost *bmov1alpha1.BareMetalHost
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(host, machine).
				WithInterceptorFuncs(interceptor.Funcs{
					Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
						patchCount++
						if patchCount == claimOnPatch {
							claimedHost = &bmov1alpha1.BareMetalHost{}
							if err := c.Get(ctx, client.ObjectKeyFromObject(host), claimedHost); err != nil {
								return err
							}
							claimedHost.Spec.ConsumerRef = consumerRefSome()
							if err := c.Update(ctx, claimedHost); err != nil {
								return err
							}
						}
						return c.Patch(ctx, obj, patch, opts...)
					},
				}).Build()
			manager, err := NewMachineManager(fakeClient, newCluster(clusterName), nil, nil, machine, logr.Discard())
			Expect(err).NotTo(HaveOccurred())

			if remove {
				err = manager.RemovePauseAnnotation(context.TODO())
			} else {
				err = manager.SetPauseAnnotation(context.TODO())
			}
			Expect(apierrors.IsConflict(err)).To(BeTrue())
			Expect(claimedHost).NotTo(BeNil())
			savedHost := &bmov1alpha1.BareMetalHost{}
			Expect(fakeClient.Get(context.TODO(), client.ObjectKeyFromObject(host), savedHost)).To(Succeed())
			Expect(savedHost).To(Equal(claimedHost))
		},
		Entry("claim before setting block-move", false, 1),
		Entry("claim between block-move and pause", false, 2),
		Entry("claim before removing block-move", false, 3),
		Entry("claim before removing pause", true, 1),
	)

	type testCaseSetHostSpec struct {
		UserDataNamespace           string
		UseCustomDeploy             *bmov1alpha1.CustomDeploy
		OverrideImage               *infrav1.Image
		ExpectedUserDataNamespace   string
		Host                        *bmov1alpha1.BareMetalHost
		ExpectedImage               *bmov1alpha1.Image
		ExpectedCustomDeploy        *bmov1alpha1.CustomDeploy
		ExpectUserData              bool
		expectNodeReuseLabelDeleted bool
		ExpectError                 bool
	}

	DescribeTable("Test SetHostSpec",
		func(tc testCaseSetHostSpec) {
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(tc.Host).Build()

			m3mconfig, infrastructureRef := newConfig(tc.UserDataNamespace,
				map[string]string{}, []infrav1.HostSelectorRequirement{}, "",
			)
			if tc.UseCustomDeploy != nil {
				m3mconfig.Spec.Image = infrav1.Image{}
				m3mconfig.Spec.CustomDeploy = infrav1.CustomDeploy{
					Method: tc.UseCustomDeploy.Method,
				}
			}
			if tc.OverrideImage != nil {
				m3mconfig.Spec.Image = *tc.OverrideImage
			}
			machine := newMachine(machineName, infrastructureRef)

			machineMgr, err := NewMachineManager(fakeClient, nil, nil, machine, m3mconfig,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			err = machineMgr.setHostSpec(context.TODO(), tc.Host)
			if tc.ExpectError {
				Expect(err).To(HaveOccurred())
				return
			}
			Expect(err).NotTo(HaveOccurred())

			// validate the saved host
			Expect(tc.Host.Spec.Online).To(BeTrue())
			if tc.ExpectedImage == nil {
				Expect(tc.Host.Spec.Image).To(BeNil())
			} else {
				Expect(*tc.Host.Spec.Image).To(Equal(*tc.ExpectedImage))
			}
			if tc.ExpectedCustomDeploy == nil {
				Expect(tc.Host.Spec.CustomDeploy).To(BeNil())
			} else {
				Expect(*tc.Host.Spec.CustomDeploy).To(Equal(*tc.ExpectedCustomDeploy))
			}
			if tc.ExpectUserData {
				Expect(tc.Host.Spec.UserData).NotTo(BeNil())
				Expect(tc.Host.Spec.UserData.Namespace).
					To(Equal(tc.ExpectedUserDataNamespace))
				Expect(tc.Host.Spec.UserData.Name).To(Equal(testUserDataSecretName))
			} else {
				Expect(tc.Host.Spec.UserData).To(BeNil())
			}
			if tc.ExpectUserData {
				Expect(tc.Host.Spec.MetaData).NotTo(BeNil())
				Expect(tc.Host.Spec.MetaData.Namespace).
					To(Equal(tc.ExpectedUserDataNamespace))
				Expect(tc.Host.Spec.MetaData.Name).To(Equal(testMetaDataSecretName))
			} else {
				Expect(tc.Host.Spec.MetaData).To(BeNil())
			}
			if tc.ExpectUserData {
				Expect(tc.Host.Spec.NetworkData).NotTo(BeNil())
				Expect(tc.Host.Spec.NetworkData.Namespace).
					To(Equal(tc.ExpectedUserDataNamespace))
				Expect(tc.Host.Spec.NetworkData.Name).To(Equal(testNetworkDataSecretName))
			} else {
				Expect(tc.Host.Spec.NetworkData).To(BeNil())
			}
		},
		Entry("User data has explicit alternate namespace", testCaseSetHostSpec{
			UserDataNamespace:         "otherns",
			ExpectedUserDataNamespace: "otherns",
			Host: newBareMetalHost("host2", nil, bmov1alpha1.StateNone,
				nil, false, "metadata", false, "", false,
			),
			ExpectedImage:  expectedImg(),
			ExpectUserData: true,
			ExpectError:    true,
		}),
		Entry("User data has no namespace", testCaseSetHostSpec{
			UserDataNamespace:         "",
			ExpectedUserDataNamespace: namespaceName,
			Host: newBareMetalHost("host2", nil, bmov1alpha1.StateNone,
				nil, false, "metadata", false, "", false,
			),
			ExpectedImage:  expectedImg(),
			ExpectUserData: true,
		}),
		Entry("Externally provisioned, same machine", testCaseSetHostSpec{
			UserDataNamespace:         "",
			ExpectedUserDataNamespace: namespaceName,
			Host: newBareMetalHost("host2", nil, bmov1alpha1.StateNone,
				nil, false, "metadata", false, "", false,
			),
			ExpectedImage:  expectedImg(),
			ExpectUserData: true,
		}),
		Entry("Using custom deploy", testCaseSetHostSpec{
			UseCustomDeploy:           expectedCustomDeployTest(),
			ExpectedUserDataNamespace: namespaceName,
			Host: newBareMetalHost("host2", nil, bmov1alpha1.StateNone,
				nil, false, "metadata", false, "", false,
			),
			ExpectedCustomDeploy: expectedCustomDeployTest(),
			ExpectUserData:       true,
		}),
		Entry("Previously provisioned, different image",
			testCaseSetHostSpec{
				UserDataNamespace:         "",
				ExpectedUserDataNamespace: namespaceName,
				Host: newBareMetalHost("host2", bmhSpecTestImg(),
					bmov1alpha1.StateNone, nil, false, "metadata", false, "", false,
				),
				ExpectedImage:  expectedImgTest(),
				ExpectUserData: false,
			},
		),
		Entry("Previously provisioned, different custom deploy",
			testCaseSetHostSpec{
				UserDataNamespace:         "",
				ExpectedUserDataNamespace: namespaceName,
				Host: newBareMetalHost("host2", bmhSpecTestCustomDeploy(),
					bmov1alpha1.StateNone, nil, false, "metadata", false, "", false,
				),
				ExpectedCustomDeploy: expectedCustomDeployTest(),
				ExpectUserData:       false,
			},
		),
		Entry("OCI image without checksum",
			testCaseSetHostSpec{
				UserDataNamespace:         "",
				ExpectedUserDataNamespace: namespaceName,
				OverrideImage: &infrav1.Image{
					URL:        "oci://example.com/image:latest",
					DiskFormat: testImageDiskFormat,
				},
				Host: newBareMetalHost("host2", nil, bmov1alpha1.StateNone,
					nil, false, "metadata", false, "", false,
				),
				ExpectedImage: &bmov1alpha1.Image{
					URL:        "oci://example.com/image:latest",
					DiskFormat: &testImageDiskFormat,
				},
				ExpectUserData: true,
			},
		),
		Entry("Non-OCI image with checksum and checksumType",
			testCaseSetHostSpec{
				UserDataNamespace:         "",
				ExpectedUserDataNamespace: namespaceName,
				OverrideImage: &infrav1.Image{
					URL:          testImageURL,
					Checksum:     ptr.To(testImageChecksumURL),
					ChecksumType: "sha256",
					DiskFormat:   testImageDiskFormat,
				},
				Host: newBareMetalHost("host2", nil, bmov1alpha1.StateNone,
					nil, false, "metadata", false, "", false,
				),
				ExpectedImage: &bmov1alpha1.Image{
					URL:          testImageURL,
					Checksum:     testImageChecksumURL,
					ChecksumType: bmov1alpha1.ChecksumType("sha256"),
					DiskFormat:   &testImageDiskFormat,
				},
				ExpectUserData: true,
			},
		),
		Entry("Whole-disk image with RootFSUUID for software RAID",
			testCaseSetHostSpec{
				UserDataNamespace:         "",
				ExpectedUserDataNamespace: namespaceName,
				OverrideImage: &infrav1.Image{
					URL:          testImageURL,
					Checksum:     ptr.To(testImageChecksumURL),
					ChecksumType: "sha256",
					DiskFormat:   testImageDiskFormat,
					RootFSUUID:   ptr.To("62003de3-90d1-4fe4-b9f1-71f3c6605205"),
				},
				Host: newBareMetalHost("host2", nil, bmov1alpha1.StateNone,
					nil, false, "metadata", false, "", false,
				),
				ExpectedImage: &bmov1alpha1.Image{
					URL:          testImageURL,
					Checksum:     testImageChecksumURL,
					ChecksumType: bmov1alpha1.ChecksumType("sha256"),
					DiskFormat:   &testImageDiskFormat,
					RootFSUUID:   ptr.To("62003de3-90d1-4fe4-b9f1-71f3c6605205"),
				},
				ExpectUserData: true,
			},
		),
	)

	DescribeTable("Test SetHostConsumerRef",
		func(tc testCaseSetHostSpec) {
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(tc.Host).Build()

			m3mconfig, infrastructureRef := newConfig(tc.UserDataNamespace,
				map[string]string{}, []infrav1.HostSelectorRequirement{}, "",
			)
			machine := newMachine(machineName, infrastructureRef)

			machineMgr, err := NewMachineManager(fakeClient, nil, nil, machine, m3mconfig,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			m3mconfig.APIVersion = ""
			err = machineMgr.setHostConsumerRef(context.TODO(), tc.Host)
			Expect(err).NotTo(HaveOccurred())

			// validate the saved host
			Expect(tc.Host.Spec.ConsumerRef).NotTo(BeNil())
			Expect(tc.Host.Spec.ConsumerRef.Name).To(Equal(m3mconfig.Name))
			Expect(tc.Host.Spec.ConsumerRef.Namespace).
				To(Equal(m3mconfig.Namespace))
			Expect(tc.Host.Spec.ConsumerRef.Kind).To(Equal(metal3MachineKind))
			Expect(tc.Host.Spec.ConsumerRef.APIVersion).To(Equal(infrav1.GroupVersion.String()))

			if tc.expectNodeReuseLabelDeleted {
				Expect(tc.Host.Labels[nodeReuseLabelName]).To(Equal(""))
			}
		},
		Entry("User data has explicit alternate namespace", testCaseSetHostSpec{
			UserDataNamespace:         "otherns",
			ExpectedUserDataNamespace: "otherns",
			Host: newBareMetalHost("host2", nil, bmov1alpha1.StateNone,
				nil, false, "metadata", false, "", false,
			),
			ExpectedImage:  expectedImg(),
			ExpectUserData: true,
		}),
		Entry("User data has no namespace", testCaseSetHostSpec{
			UserDataNamespace:         "",
			ExpectedUserDataNamespace: namespaceName,
			Host: newBareMetalHost("host2", nil, bmov1alpha1.StateNone,
				nil, false, "metadata", false, "", false,
			),
			ExpectedImage:  expectedImg(),
			ExpectUserData: true,
		}),
		Entry("Externally provisioned, same machine", testCaseSetHostSpec{
			UserDataNamespace:         "",
			ExpectedUserDataNamespace: namespaceName,
			Host: newBareMetalHost("host2", nil, bmov1alpha1.StateNone,
				nil, false, "metadata", false, "", false,
			),
			ExpectedImage:  expectedImg(),
			ExpectUserData: true,
		}),
		Entry("Previously provisioned, different image",
			testCaseSetHostSpec{
				UserDataNamespace:         "",
				ExpectedUserDataNamespace: namespaceName,
				Host: newBareMetalHost("host2", bmhSpecTestImg(),
					bmov1alpha1.StateNone, nil, false, "metadata", false, "", false,
				),
				ExpectedImage:  expectedImgTest(),
				ExpectUserData: false,
			},
		),
		Entry("Previously provisioned, different custom deploy",
			testCaseSetHostSpec{
				UserDataNamespace:         "",
				ExpectedUserDataNamespace: namespaceName,
				Host: newBareMetalHost("host2", bmhSpecTestCustomDeploy(),
					bmov1alpha1.StateNone, nil, false, "metadata", false, "", false,
				),
				ExpectedCustomDeploy: expectedCustomDeployTest(),
				ExpectUserData:       false,
			},
		),
	)

	Describe("Test Exists function", func() {
		host := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "somehost",
				Namespace: namespaceName,
			},
		}
		fakeClient := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(&host).Build()

		type testCaseExists struct {
			Machine   *clusterv1.Machine
			M3Machine *infrav1.Metal3Machine
			Expected  bool
		}

		DescribeTable("Test Exists function",
			func(tc testCaseExists) {
				machineMgr, err := NewMachineManager(fakeClient, nil, nil, tc.Machine,
					tc.M3Machine, logr.Discard(),
				)
				Expect(err).NotTo(HaveOccurred())

				result, err := machineMgr.exists(context.TODO())
				Expect(err).NotTo(HaveOccurred())
				Expect(result).To(Equal(tc.Expected))
			},
			Entry("Failed to find the existing host", testCaseExists{
				Machine: &clusterv1.Machine{},
				M3Machine: newMetal3Machine(metal3machineName, nil, nil,
					m3mObjectMetaWithSomeAnnotations(),
				),
				Expected: true,
			}),
			Entry("Found host even though annotation value is incorrect",
				testCaseExists{
					Machine: &clusterv1.Machine{},
					M3Machine: newMetal3Machine(metal3machineName, nil, nil,
						m3mObjectMetaWithInvalidAnnotations(),
					),
					Expected: false,
				},
			),
			Entry("Found host even though annotation not present", testCaseExists{
				Machine: &clusterv1.Machine{},
				M3Machine: newMetal3Machine("", nil, nil,
					m3mObjectMetaEmptyAnnotations(),
				),
				Expected: false,
			}),
		)
	})

	Describe("Test GetHost", func() {
		host := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:      baremetalhostName,
				Namespace: namespaceName,
			},
		}
		fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(&host).Build()

		type testCaseGetHost struct {
			Machine       *clusterv1.Machine
			M3Machine     *infrav1.Metal3Machine
			ExpectPresent bool
		}

		DescribeTable("Test GetHost",
			func(tc testCaseGetHost) {
				machineMgr, err := NewMachineManager(fakeClient, nil, nil, tc.Machine,
					tc.M3Machine, logr.Discard(),
				)
				Expect(err).NotTo(HaveOccurred())

				result, _, err := machineMgr.getHost(context.TODO())
				Expect(err).NotTo(HaveOccurred())
				if tc.ExpectPresent {
					Expect(result).NotTo(BeNil())
				} else {
					Expect(result).To(BeNil())
				}
			},
			Entry("Should find the expected host", testCaseGetHost{
				Machine: &clusterv1.Machine{},
				M3Machine: newMetal3Machine(metal3machineName, nil, nil,
					m3mObjectMetaWithValidAnnotations(),
				),
				ExpectPresent: true,
			}),
			Entry("Should not find the host, annotation value incorrect",
				testCaseGetHost{
					Machine: &clusterv1.Machine{},
					M3Machine: newMetal3Machine(metal3machineName, nil, nil,
						m3mObjectMetaWithInvalidAnnotations(),
					),
					ExpectPresent: false,
				},
			),
			Entry("Should not find the host, annotation not present", testCaseGetHost{
				Machine: &clusterv1.Machine{},
				M3Machine: newMetal3Machine(metal3machineName, nil, nil,
					m3mObjectMetaEmptyAnnotations(),
				),
				ExpectPresent: false,
			}),
			Entry("Should find host in own namespace when annotation contains a foreign namespace prefix",
				testCaseGetHost{
					Machine: &clusterv1.Machine{},
					M3Machine: newMetal3Machine(metal3machineName, nil, nil,
						&metav1.ObjectMeta{
							Name:      metal3machineName,
							Namespace: namespaceName,
							Annotations: map[string]string{
								HostAnnotation: "other-namespace/" + baremetalhostName,
							},
						},
					),
					ExpectPresent: true,
				},
			),
			Entry("Should not find host in other namespace",
				// The BMH is in namespaceName for all these tests.
				// We should not be able to find any BMH in the other-namespace,
				// where the M3M is located in this test.
				testCaseGetHost{
					Machine: &clusterv1.Machine{},
					M3Machine: newMetal3Machine(metal3machineName, nil, nil,
						&metav1.ObjectMeta{
							Name:      metal3machineName,
							Namespace: "other-namespace",
							Annotations: map[string]string{
								HostAnnotation: namespaceName + "/" + baremetalhostName,
							},
						},
					),
					ExpectPresent: false,
				},
			),
		)
	})

	type testCaseGetSetProviderID struct {
		Machine       *clusterv1.Machine
		M3Machine     *infrav1.Metal3Machine
		Host          *bmov1alpha1.BareMetalHost
		ExpectPresent bool
		ExpectError   bool
	}

	Describe("Test utility functions", func() {
		type testCaseSmallFunctions struct {
			Machine        *clusterv1.Machine
			M3Machine      *infrav1.Metal3Machine
			ExpectCtrlNode bool
		}

		host := bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:      baremetalhostName,
				Namespace: namespaceName,
			},
		}
		fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(&host).Build()

		DescribeTable("Test small functions",
			func(tc testCaseSmallFunctions) {
				machineMgr, err := NewMachineManager(fakeClient, nil, nil, tc.Machine,
					tc.M3Machine, logr.Discard(),
				)
				Expect(err).NotTo(HaveOccurred())

				role := machineMgr.role()
				if tc.ExpectCtrlNode {
					Expect(role).To(Equal("control-plane"))
				} else {
					Expect(role).To(Equal("node"))
				}

				isCtrlPlane := machineMgr.isControlPlane()
				if tc.ExpectCtrlNode {
					Expect(isCtrlPlane).To(BeTrue())
				} else {
					Expect(isCtrlPlane).To(BeFalse())
				}
			},
			Entry("Test small functions, worker node", testCaseSmallFunctions{
				Machine: newMachine("", nil),
				M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
					m3mObjectMetaEmptyAnnotations(),
				),
				ExpectCtrlNode: false,
			}),
			Entry("Test small functions, control plane node", testCaseSmallFunctions{
				Machine: &clusterv1.Machine{
					TypeMeta: metav1.TypeMeta{
						Kind:       "Machine",
						APIVersion: clusterv1.GroupVersion.String(),
					},
					ObjectMeta: metav1.ObjectMeta{
						Name:      machineName,
						Namespace: namespaceName,
						Labels: map[string]string{
							clusterv1.MachineControlPlaneLabel: "labelHere",
						},
					},
				},
				M3Machine: newMetal3Machine(metal3machineName, m3mSpec(), nil,
					m3mObjectMetaEmptyAnnotations(),
				),
				ExpectCtrlNode: true,
			}),
		)
	})

	type testCaseEnsureAnnotation struct {
		Machine          clusterv1.Machine
		Host             *bmov1alpha1.BareMetalHost
		M3Machine        *infrav1.Metal3Machine
		ExpectAnnotation bool
	}

	DescribeTable("Test EnsureAnnotation",
		func(tc testCaseEnsureAnnotation) {
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(tc.M3Machine).Build()
			machineMgr, err := NewMachineManager(fakeClient, nil, nil, &tc.Machine,
				tc.M3Machine, logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			err = machineMgr.ensureAnnotation(context.TODO(), tc.Host)
			Expect(err).NotTo(HaveOccurred())

			annotations := tc.M3Machine.ObjectMeta.GetAnnotations()
			if !tc.ExpectAnnotation {
				Expect(annotations).To(BeNil())
			} else {
				Expect(annotations).NotTo(BeNil())
				Expect(annotations[HostAnnotation]).
					To(Equal(tc.M3Machine.Annotations[HostAnnotation]))
			}

			ok := machineMgr.HasAnnotation()
			if tc.ExpectAnnotation {
				Expect(ok).To(BeTrue())
			} else {
				Expect(ok).To(BeFalse())
			}
		},
		Entry("Annotation exists and is correct", testCaseEnsureAnnotation{
			Machine: clusterv1.Machine{},
			M3Machine: newMetal3Machine(metal3machineName, nil, nil,
				m3mObjectMetaWithValidAnnotations(),
			),
			Host: newBareMetalHost(baremetalhostName, nil, bmov1alpha1.StateNone, nil,
				false, "metadata", false, "", false,
			),
			ExpectAnnotation: true,
		}),
		Entry("Annotation exists but is wrong", testCaseEnsureAnnotation{
			Machine: clusterv1.Machine{},
			M3Machine: newMetal3Machine(metal3machineName, nil, nil,
				m3mObjectMetaWithInvalidAnnotations(),
			),
			Host: newBareMetalHost(baremetalhostName, nil, bmov1alpha1.StateNone,
				nil, false, "metadata", false, "", false,
			),
			ExpectAnnotation: true,
		}),
		Entry("Annotations are empty", testCaseEnsureAnnotation{
			Machine: clusterv1.Machine{},
			M3Machine: newMetal3Machine(metal3machineName, nil, nil,
				m3mObjectMetaEmptyAnnotations(),
			),
			Host: newBareMetalHost(baremetalhostName, nil, bmov1alpha1.StateNone,
				nil, false, "metadata", false, "", false,
			),
			ExpectAnnotation: true,
		}),
		Entry("Annotations are nil", testCaseEnsureAnnotation{
			Machine: clusterv1.Machine{},
			M3Machine: newMetal3Machine("", nil, nil,
				m3mObjectMetaNoAnnotations(),
			),
			Host: newBareMetalHost(baremetalhostName, nil, bmov1alpha1.StateNone,
				nil, false, "metadata", false, "", false,
			),
			ExpectAnnotation: true,
		}),
	)

	type testCaseDelete struct {
		Host                *bmov1alpha1.BareMetalHost
		Secret              *corev1.Secret
		Machine             *clusterv1.Machine
		M3Machine           *infrav1.Metal3Machine
		ControlPlane        *controlplanev1.KubeadmControlPlane
		BMCSecret           *corev1.Secret
		ExpectedConsumerRef *corev1.ObjectReference
		ExpectError         bool
		ExpectRequeue       bool
		//		ExpectedResult                  error
		ExpectSecretDeleted             bool
		ExpectClusterLabelDeleted       bool
		ExpectedPausedAnnotationDeleted bool
		// ExpectedRemediationAnnotationDeleted asserts that any
		// reboot.metal3.io/metal3-remediation-* annotation left behind by the
		// remediation controller is stripped from the BMH on Machine deletion.
		ExpectedRemediationAnnotationDeleted bool
		// ExpectedRetainedAnnotations are annotations that must still be present
		// on the BMH afterwards, to prove the cleanup is not over-broad.
		ExpectedRetainedAnnotations map[string]string
		NodeReuseEnabled            bool
		MachineIsControlPlane       bool
		MachineIsNotControlPlane    bool
		ExpectedBMHOnlineStatus     bool
		capm3fasttrack              string
		Cluster                     *clusterv1.Cluster
		Metal3MachineTemplate       *infrav1.Metal3MachineTemplate
		MachineSet                  *clusterv1.MachineSet
		ExpectedNodeReuseValue      string
		FailingResource             *client.ObjectKey
	}

	DescribeTable("Test Delete function",
		func(tc testCaseDelete) {
			objects := []client.Object{tc.M3Machine}
			if tc.Host != nil {
				objects = append(objects, tc.Host)
			}
			if tc.Secret != nil {
				objects = append(objects, tc.Secret)
			}
			if tc.BMCSecret != nil {
				objects = append(objects, tc.BMCSecret)
			}
			if tc.Metal3MachineTemplate != nil {
				objects = append(objects, tc.Metal3MachineTemplate)
			}
			if tc.MachineSet != nil {
				objects = append(objects, tc.MachineSet)
			}
			if tc.ControlPlane != nil {
				objects = append(objects, tc.ControlPlane)
			}
			Capm3FastTrack = tc.capm3fasttrack

			scheme := setupSchemeMm()
			Expect(controlplanev1.AddToScheme(scheme)).To(Succeed())

			fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
			if tc.FailingResource != nil {
				fakeClient = &FailingClient{WithWatch: fakeClient, FailingResource: *tc.FailingResource}
			}

			machineMgr, err := NewMachineManager(fakeClient, tc.Cluster, nil, tc.Machine,
				tc.M3Machine, logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			err = machineMgr.Delete(context.TODO())

			if tc.ExpectError || tc.ExpectRequeue {
				Expect(err).To(HaveOccurred())
				if tc.ExpectRequeue {
					Expect(err).To(BeAssignableToTypeOf(ReconcileError{}))
				} else {
					Expect(err).NotTo(BeAssignableToTypeOf(ReconcileError{}))
				}
			} else {
				Expect(err).NotTo(HaveOccurred())
			}

			if tc.Host != nil {
				key := client.ObjectKey{
					Name:      tc.Host.Name,
					Namespace: tc.Host.Namespace,
				}
				host := bmov1alpha1.BareMetalHost{}

				err = fakeClient.Get(context.TODO(), key, &host)
				Expect(err).NotTo(HaveOccurred())

				name := ""
				kind := ""
				expectedName := ""
				expectedKind := ""
				if host.Spec.ConsumerRef != nil {
					name = host.Spec.ConsumerRef.Name
					kind = host.Spec.ConsumerRef.Kind
				}
				if tc.ExpectedConsumerRef != nil {
					expectedName = tc.ExpectedConsumerRef.Name
					expectedKind = tc.ExpectedConsumerRef.Kind
				}
				Expect(name).To(Equal(expectedName))
				Expect(kind).To(Equal(expectedKind))
				if tc.NodeReuseEnabled {
					Expect(kind).To(Equal("Cluster"))
				}
				if machineMgr.Metal3Machine.Status.MetaData == nil {
					Expect(host.Spec.MetaData).NotTo(BeNil())
				}
				if machineMgr.Metal3Machine.Status.NetworkData == nil {
					Expect(host.Spec.NetworkData).NotTo(BeNil())
				}
				if machineMgr.Metal3Machine.Status.UserData == nil {
					Expect(host.Spec.UserData).NotTo(BeNil())
				}
			}

			tmpBootstrapSecret := corev1.Secret{}
			if tc.M3Machine.Status.UserData != nil {
				key := client.ObjectKey{
					Name:      tc.M3Machine.Status.UserData.Name,
					Namespace: tc.M3Machine.Status.UserData.Namespace,
				}
				err = fakeClient.Get(context.TODO(), key, &tmpBootstrapSecret)
				if tc.ExpectSecretDeleted {
					Expect(err).To(HaveOccurred())
					Expect(apierrors.IsNotFound(err)).To(BeTrue())
				} else {
					Expect(err).NotTo(HaveOccurred())
				}
			}
			if tc.ExpectedPausedAnnotationDeleted {
				// get the saved host
				savedHost := bmov1alpha1.BareMetalHost{}
				err = fakeClient.Get(context.TODO(),
					client.ObjectKey{
						Name:      tc.Host.Name,
						Namespace: tc.Host.Namespace,
					},
					&savedHost,
				)
				Expect(err).NotTo(HaveOccurred())
				Expect(savedHost.Annotations[bmov1alpha1.PausedAnnotation]).NotTo(Equal(PausedAnnotationKey))
			}

			if tc.ExpectedRemediationAnnotationDeleted || len(tc.ExpectedRetainedAnnotations) > 0 {
				savedHost := bmov1alpha1.BareMetalHost{}
				err = fakeClient.Get(context.TODO(),
					client.ObjectKey{
						Name:      tc.Host.Name,
						Namespace: tc.Host.Namespace,
					},
					&savedHost,
				)
				Expect(err).NotTo(HaveOccurred())

				if tc.ExpectedRemediationAnnotationDeleted {
					for key := range savedHost.Annotations {
						Expect(key).NotTo(HavePrefix(PowerOffAnnotationPrefix),
							"remediation power off annotation must not survive Machine deletion, "+
								"otherwise the host stays held powered off forever")
					}
				}
				for key, value := range tc.ExpectedRetainedAnnotations {
					Expect(savedHost.Annotations).To(HaveKeyWithValue(key, value),
						"unrelated annotations must not be removed")
				}
			}

			if tc.ExpectClusterLabelDeleted {
				// get the saved host
				savedHost := bmov1alpha1.BareMetalHost{}
				err = fakeClient.Get(context.TODO(),
					client.ObjectKey{
						Name:      tc.Host.Name,
						Namespace: tc.Host.Namespace,
					},
					&savedHost,
				)
				Expect(err).NotTo(HaveOccurred())
				// get the BMC credential
				savedCred := corev1.Secret{}
				err = fakeClient.Get(context.TODO(),
					client.ObjectKey{
						Name:      savedHost.Spec.BMC.CredentialsName,
						Namespace: savedHost.Namespace,
					},
					&savedCred,
				)
				Expect(err).NotTo(HaveOccurred())
				Expect(savedHost.Labels[clusterv1.ClusterNameLabel]).To(Equal(""))
				Expect(savedCred.Labels[clusterv1.ClusterNameLabel]).To(Equal(""))
				// Other labels are not removed
				Expect(savedHost.Labels["foo"]).To(Equal("bar"))
				Expect(savedCred.Labels["foo"]).To(Equal("bar"))
			}

			if tc.Host != nil {
				savedbmh := bmov1alpha1.BareMetalHost{}
				err = fakeClient.Get(context.TODO(),
					client.ObjectKey{
						Name:      tc.Host.Name,
						Namespace: tc.Host.Namespace,
					},
					&savedbmh,
				)
				Expect(err).NotTo(HaveOccurred())
				if tc.capm3fasttrack == "" {
					Expect(Capm3FastTrack).To(Equal("false"))
				}
				Expect(savedbmh.Spec.Online).To(Equal(tc.ExpectedBMHOnlineStatus))
				if tc.NodeReuseEnabled {
					Expect(savedbmh.Labels).ToNot(BeNil())
					Expect(savedbmh.Labels[nodeReuseLabelName]).To(Equal(tc.ExpectedNodeReuseValue))
				}
			}
		},
		Entry("Deprovisioning needed", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpec(),
				bmov1alpha1.StateProvisioned, bmhStatus(), false, "metadata", true, "", false,
			),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			ExpectedConsumerRef:     consumerRef(),
			ExpectRequeue:           true,
			Secret:                  newSecret(),
			ExpectedBMHOnlineStatus: false,
		}),
		Entry("No Host status, deprovisioning needed", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpec(), bmov1alpha1.StateNone,
				nil, false, "metadata", true, "", false,
			),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			ExpectedConsumerRef:     consumerRef(),
			ExpectRequeue:           true,
			Secret:                  newSecret(),
			ExpectedBMHOnlineStatus: false,
		}),
		Entry("No Host status, no deprovisioning needed", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpecNoImg(), bmov1alpha1.StateNone, nil,
				false, "metadata", true, "", false,
			),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			Secret:              newSecret(),
			ExpectSecretDeleted: false,
		}),
		Entry("Deprovisioning in progress", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpecNoImg(),
				bmov1alpha1.StateDeprovisioning, bmhStatus(), false, "metadata", true, "", false,
			),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			ExpectedConsumerRef: consumerRef(),
			ExpectRequeue:       true,
			Secret:              newSecret(),
		}),
		Entry("Externally provisioned host should be powered down", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpecNoImg(),
				bmov1alpha1.StateExternallyProvisioned, bmhPowerStatus(), true, "metadata", true, "", false,
			),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			ExpectedConsumerRef: consumerRef(),
			ExpectRequeue:       true,
			// ExpectedResult:      ReconcileError{nil, TransientErrorType, time.Second * 30},
			Secret: newSecret(),
		}),
		Entry("Consumer ref should be removed from externally provisioned host",
			testCaseDelete{
				Host: newBareMetalHost(baremetalhostName, bmhSpecNoImg(),
					bmov1alpha1.StateExternallyProvisioned, bmhPowerStatus(), false, "metadata", true, "", false,
				),
				Machine: newMachine(machineName, nil),
				M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
					m3mObjectMetaWithValidAnnotations(),
				),
				Secret:              newSecret(),
				ExpectSecretDeleted: false,
			},
		),
		Entry("Consumer ref should be removed from unmanaged host",
			testCaseDelete{
				Host: newBareMetalHost(baremetalhostName, bmhSpecNoImg(),
					bmov1alpha1.StateUnmanaged, bmhPowerStatus(), false, "metadata", true, "", false,
				),
				Machine: newMachine(machineName, nil),
				M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
					m3mObjectMetaWithValidAnnotations(),
				),
				Secret:              newSecret(),
				ExpectSecretDeleted: false,
			},
		),
		Entry("Consumer ref should be removed, BMH state is available", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpecNoImg(), bmov1alpha1.StateAvailable,
				bmhStatus(), false, "metadata", true, "", false,
			),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			Secret:              newSecret(),
			ExpectSecretDeleted: false,
		}),
		Entry("Consumer ref should be removed", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpecNoImg(), bmov1alpha1.StateReady,
				bmhStatus(), false, "metadata", true, "", false,
			),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			Secret:              newSecret(),
			ExpectSecretDeleted: false,
		}),
		Entry("Consumer ref should be removed, secret not deleted", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpecNoImg(), bmov1alpha1.StateReady,
				bmhStatus(), false, "metadata", true, "", false,
			),
			Machine: &clusterv1.Machine{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "myns2",
				},
				Spec: clusterv1.MachineSpec{
					Bootstrap: clusterv1.Bootstrap{
						DataSecretName: ptr.To("Foobar"),
					},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			Secret: newSecret(),
		}),
		Entry("Consumer ref does not match, so it should not be removed",
			testCaseDelete{
				Host: newBareMetalHost(baremetalhostName, bmhSpecSomeImg(),
					bmov1alpha1.StateProvisioned, bmhStatus(), false, "metadata", true, "", false,
				),
				Machine: newMachine("", nil),
				M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
					m3mObjectMetaWithValidAnnotations(),
				),
				ExpectedConsumerRef:     consumerRefSome(),
				Secret:                  newSecret(),
				ExpectedBMHOnlineStatus: true,
			},
		),
		Entry("No consumer ref, so this is a no-op", testCaseDelete{
			Host:    newBareMetalHost(baremetalhostName, nil, bmov1alpha1.StateNone, nil, false, "metadata", true, "", false),
			Machine: newMachine("", nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			Secret:              newSecret(),
			ExpectSecretDeleted: false,
		}),
		Entry("No host at all, so this is a no-op", testCaseDelete{
			Host:    nil,
			Machine: newMachine("", nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			Secret:              newSecret(),
			ExpectSecretDeleted: false,
		}),
		Entry("dataSecretName set, deleting secret", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpecNoImg(), bmov1alpha1.StateNone, nil,
				false, "metadata", true, "", false,
			),
			Machine: &clusterv1.Machine{
				ObjectMeta: testObjectMeta("", namespaceName, ""),
				Spec: clusterv1.MachineSpec{
					Bootstrap: clusterv1.Bootstrap{
						DataSecretName: ptr.To(metal3machineName + "-user-data"),
					},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			Secret:              newSecret(),
			ExpectSecretDeleted: false,
		}),
		Entry("Clusterlabel should be removed", testCaseDelete{
			Machine:                   newMachine(machineName, nil),
			M3Machine:                 newMetal3Machine(metal3machineName, m3mSpecAll(), m3mSecretStatus(), m3mObjectMetaWithValidAnnotations()),
			Host:                      newBareMetalHost(baremetalhostName, bmhSpecBMC(), bmov1alpha1.StateNone, nil, false, "metadata", true, "", false),
			BMCSecret:                 newBMCSecret("mycredentials", true),
			ExpectSecretDeleted:       true,
			ExpectClusterLabelDeleted: true,
		}),
		Entry("PausedAnnotation/CAPM3 should be removed", testCaseDelete{
			Machine:   newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, m3mSpecAll(), m3mSecretStatus(), m3mObjectMetaWithValidAnnotations()),
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: *bmhObjectMetaWithValidCAPM3PausedAnnotations(),
				Spec:       *bmhSpecBMC(),
				Status: bmov1alpha1.BareMetalHostStatus{
					Provisioning: bmov1alpha1.ProvisionStatus{
						State: bmov1alpha1.StateNone,
					},
					PoweredOn: false,
				},
			},
			BMCSecret:                       newBMCSecret("mycredentials", false),
			ExpectSecretDeleted:             true,
			ExpectedPausedAnnotationDeleted: true,
		}),
		// Regression guard: if the owning Machine is deleted while a
		// Metal3Remediation is in PhaseRunning, the remediation CR is garbage
		// collected and RemovePowerOffAnnotation is never reached, so Delete()
		// is the last chance to drop the annotation. Leaving it behind holds the
		// BareMetalHost powered off indefinitely.
		Entry("Orphaned remediation power off annotation should be removed", testCaseDelete{
			Machine:   newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, m3mSpecAll(), m3mSecretStatus(), m3mObjectMetaWithValidAnnotations()),
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: *bmhObjectMetaWithRemediationPowerOffAnnotation(),
				Spec:       *bmhSpecBMC(),
				Status: bmov1alpha1.BareMetalHostStatus{
					Provisioning: bmov1alpha1.ProvisionStatus{
						State: bmov1alpha1.StateNone,
					},
					PoweredOn: false,
				},
			},
			BMCSecret:                            newBMCSecret("mycredentials", false),
			ExpectSecretDeleted:                  true,
			ExpectedRemediationAnnotationDeleted: true,
			ExpectedRetainedAnnotations: map[string]string{
				"reboot.metal3.io/some-other-requester": `{"mode":"soft"}`,
				"example.com/keep-me":                   "yes",
			},
		}),
		Entry("No clusterLabel in BMH or BMC Secret so this is a no-op ", testCaseDelete{
			Machine:                   newMachine(machineName, nil),
			M3Machine:                 newMetal3Machine(metal3machineName, m3mSpecAll(), m3mSecretStatus(), m3mObjectMetaWithValidAnnotations()),
			Host:                      newBareMetalHost(baremetalhostName, bmhSpecBMC(), bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
			BMCSecret:                 newBMCSecret("mycredentials", false),
			ExpectSecretDeleted:       true,
			ExpectClusterLabelDeleted: false,
		}),
		Entry("BMH MetaData, NetworkData and UserData should not be cleaned on deprovisioning", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpecSomeImg(),
				bmov1alpha1.StateProvisioned, bmhStatus(), false, "metadata", true, "", false,
			),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatusNil(),
				m3mObjectMetaWithValidAnnotations(),
			),
			Secret:                  newSecret(),
			ExpectedConsumerRef:     consumerRefSome(),
			capm3fasttrack:          "false",
			ExpectedBMHOnlineStatus: true,
		}),
		Entry("Capm3FastTrack is set to false, AutomatedCleaning mode is set to metadata, set bmh online field to false, DisablePowerOff set to false set bmh online field to false", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpec(),
				bmov1alpha1.StateDeprovisioning, bmhStatus(), false, "metadata", true, "", false),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			ExpectRequeue:           true,
			ExpectedConsumerRef:     consumerRef(),
			Secret:                  newSecret(),
			capm3fasttrack:          "false",
			ExpectedBMHOnlineStatus: false,
		}),
		Entry("Capm3FastTrack is set to true, AutomatedCleaning mode is set to metadata, set bmh online field to true, DisablePowerOff set to false set bmh online field to false", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpec(),
				bmov1alpha1.StateDeprovisioning, bmhStatus(), false, "metadata", true, "", false),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			ExpectRequeue:           true,
			ExpectedConsumerRef:     consumerRef(),
			Secret:                  newSecret(),
			capm3fasttrack:          "true",
			ExpectedBMHOnlineStatus: true,
		}),
		Entry("Capm3FastTrack is set to false, AutomatedCleaning mode is set to disabled, set bmh online field to false, DisablePowerOff set to false set bmh online field to false", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpec(),
				bmov1alpha1.StateDeprovisioning, bmhStatus(), false, "disabled", true, "", false),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			ExpectRequeue:           true,
			ExpectedConsumerRef:     consumerRef(),
			Secret:                  newSecret(),
			capm3fasttrack:          "false",
			ExpectedBMHOnlineStatus: false,
		}),
		Entry("Capm3FastTrack is set to true, AutomatedCleaning mode is set to disabled, set bmh online field to false, DisablePowerOff set to false set bmh online field to false", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpec(),
				bmov1alpha1.StateDeprovisioning, bmhStatus(), false, "disabled", true, "", false),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			ExpectRequeue:           true,
			ExpectedConsumerRef:     consumerRef(),
			capm3fasttrack:          "true",
			Secret:                  newSecret(),
			ExpectedBMHOnlineStatus: false,
		}),
		Entry("Capm3FastTrack is empty, AutomatedCleaning mode is set to disabled, set bmh online field to false, DisablePowerOff set to false set bmh online field to false", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpec(),
				bmov1alpha1.StateDeprovisioning, bmhStatus(), false, "disabled", true, "", false),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			ExpectRequeue:           true,
			ExpectedConsumerRef:     consumerRef(),
			capm3fasttrack:          "",
			Secret:                  newSecret(),
			ExpectedBMHOnlineStatus: false,
		}),
		Entry("Capm3FastTrack is empty, AutomatedCleaning mode is set to metadata, set bmh online field to false, DisablePowerOff set to false set bmh online field to false", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpec(),
				bmov1alpha1.StateDeprovisioning, bmhStatus(), false, "metadata", true, "", false),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			ExpectRequeue:           true,
			ExpectedConsumerRef:     consumerRef(),
			capm3fasttrack:          "",
			Secret:                  newSecret(),
			ExpectedBMHOnlineStatus: false,
		}),
		Entry("Capm3FastTrack is empty, AutomatedCleaning mode is set to disabled, DisablePowerOff set to true set bmh online field to true", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpec(),
				bmov1alpha1.StateDeprovisioning, bmhStatus(), false, "metadata", true, "", true),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			ExpectRequeue:           true,
			ExpectedConsumerRef:     consumerRef(),
			capm3fasttrack:          "",
			Secret:                  newSecret(),
			ExpectedBMHOnlineStatus: true,
		}),
		Entry("Capm3FastTrack is empty, AutomatedCleaning mode is set to metadata, DisablePowerOff set to true set bmh online field to true", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpec(),
				bmov1alpha1.StateDeprovisioning, bmhStatus(), false, "metadata", true, "", true),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			ExpectRequeue:           true,
			ExpectedConsumerRef:     consumerRef(),
			capm3fasttrack:          "",
			Secret:                  newSecret(),
			ExpectedBMHOnlineStatus: true,
		}),
		Entry("Capm3FastTrack is true, AutomatedCleaning mode is set to disabled, DisablePowerOff set to true set bmh online field to true", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpec(),
				bmov1alpha1.StateDeprovisioning, bmhStatus(), false, "disabled", true, "", true),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			ExpectRequeue:           true,
			ExpectedConsumerRef:     consumerRef(),
			capm3fasttrack:          "true",
			Secret:                  newSecret(),
			ExpectedBMHOnlineStatus: true,
		}),
		Entry("Capm3FastTrack is true, AutomatedCleaning mode is set to metadata, DisablePowerOff set to true set bmh online field to true", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName, bmhSpec(),
				bmov1alpha1.StateDeprovisioning, bmhStatus(), false, "metadata", true, "", true),
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations(),
			),
			ExpectRequeue:           true,
			ExpectedConsumerRef:     consumerRef(),
			capm3fasttrack:          "true",
			Secret:                  newSecret(),
			ExpectedBMHOnlineStatus: true,
		}),
		Entry("NodeReuse enabled, machine is worker, no error expected", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName,
				&bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: consumerRef(),
					Online:      false,
				},
				bmov1alpha1.StateNone,
				&bmov1alpha1.BareMetalHostStatus{
					Provisioning: bmov1alpha1.ProvisionStatus{
						State: bmov1alpha1.StateNone,
					},
				}, false, "metadata", true, "", false),
			Machine: &clusterv1.Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:      machineName,
					Namespace: namespaceName,
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: clusterv1.GroupVersion.String(),
							Name:       "myMachineSet",
							UID:        "123456789",
							Kind:       "MachineSet",
						},
					},
				},
				Spec: clusterv1.MachineSpec{
					Bootstrap: clusterv1.Bootstrap{
						DataSecretName: ptr.To(metal3machineName + "-user-data")},
				},
			},
			MachineSet: &clusterv1.MachineSet{
				TypeMeta: metav1.TypeMeta{
					APIVersion: clusterv1.GroupVersion.String(),
					Kind:       "MachineSet",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "myMachineSet",
					Namespace: namespaceName,
					UID:       "123456789",
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "MachineDeployment",
							Name:       "test1",
						},
					},
				},
				Spec: clusterv1.MachineSetSpec{
					Template: clusterv1.MachineTemplateSpec{
						Spec: clusterv1.MachineSpec{
							InfrastructureRef: clusterv1.ContractVersionedObjectReference{
								Kind:     "Metal3MachineTemplate",
								Name:     "abc",
								APIGroup: infrav1.GroupVersion.Group,
							},
						},
					},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				&metav1.ObjectMeta{
					Name:      metal3machineName,
					Namespace: namespaceName,
					OwnerReferences: []metav1.OwnerReference{
						{
							Kind:       "MachineSet",
							APIVersion: infrav1.GroupVersion.String(),
							Name:       "test1",
							UID:        "123456789",
						},
						{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "Machine",
							Name:       "test1-bwjsg",
							UID:        "070f03fb-b0e1-4863-9d95-7fd681d8d257",
						},
					},
					Labels: map[string]string{
						clusterv1.ClusterNameLabel: clusterName,
					},
					Annotations: map[string]string{
						HostAnnotation:                           namespaceName + "/" + baremetalhostName,
						"cluster.x-k8s.io/cloned-from-name":      "abc",
						"cluster.x-k8s.io/cloned-from-groupkind": infrav1.ClonedFromGroupKind,
					},
				}),
			Cluster:             newCluster(clusterName),
			Secret:              newSecret(),
			ExpectSecretDeleted: false,
			Metal3MachineTemplate: &infrav1.Metal3MachineTemplate{
				TypeMeta: metav1.TypeMeta{
					APIVersion: infrav1.GroupVersion.String(),
					Kind:       "Metal3MachineTemplate",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "abc",
					Namespace: namespaceName,
				},
				Spec: infrav1.Metal3MachineTemplateSpec{
					Template: infrav1.Metal3MachineTemplateResource{
						Spec: infrav1.Metal3MachineSpec{
							AutomatedCleaningMode: infrav1.CleaningModeDisabled,
						},
					},
					NodeReuse: ptr.To(true),
				}},
			NodeReuseEnabled:       true,
			ExpectedNodeReuseValue: "md-test1",
			ExpectedConsumerRef: &corev1.ObjectReference{
				Name:       "baremetal-testcluster",
				Namespace:  namespaceName,
				Kind:       "Cluster",
				APIVersion: clusterv1.GroupVersion.String(),
			},
		}),
		Entry("NodeReuse enabled, machine is worker. Transient error on fetching machineSet is seen", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName,
				&bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: consumerRef(),
					Online:      false,
				},
				bmov1alpha1.StateNone,
				&bmov1alpha1.BareMetalHostStatus{
					Provisioning: bmov1alpha1.ProvisionStatus{
						State: bmov1alpha1.StateNone,
					},
				}, false, "metadata", true, "", false),
			Machine: &clusterv1.Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:      machineName,
					Namespace: namespaceName,
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: clusterv1.GroupVersion.String(),
							Name:       "myMachineSet",
							UID:        "123456789",
							Kind:       "MachineSet",
						},
					},
				},
				Spec: clusterv1.MachineSpec{
					Bootstrap: clusterv1.Bootstrap{
						DataSecretName: ptr.To(metal3machineName + "-user-data")},
				},
			},
			MachineSet: &clusterv1.MachineSet{
				TypeMeta: metav1.TypeMeta{
					APIVersion: clusterv1.GroupVersion.String(),
					Kind:       "MachineSet",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "myMachineSet",
					Namespace: namespaceName,
					UID:       "123456789",
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "MachineDeployment",
							Name:       "test1",
						},
					},
				},
				Spec: clusterv1.MachineSetSpec{
					Template: clusterv1.MachineTemplateSpec{
						Spec: clusterv1.MachineSpec{
							InfrastructureRef: clusterv1.ContractVersionedObjectReference{
								Kind:     "Metal3MachineTemplate",
								Name:     "abc",
								APIGroup: infrav1.GroupVersion.Group,
							},
						},
					},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				&metav1.ObjectMeta{
					Name:      metal3machineName,
					Namespace: namespaceName,
					OwnerReferences: []metav1.OwnerReference{
						{
							Kind:       "MachineSet",
							APIVersion: infrav1.GroupVersion.String(),
							Name:       "test1",
							UID:        "123456789",
						},
						{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "Machine",
							Name:       "test1-bwjsg",
							UID:        "070f03fb-b0e1-4863-9d95-7fd681d8d257",
						},
					},
					Labels: map[string]string{
						clusterv1.ClusterNameLabel: clusterName,
					},
					Annotations: map[string]string{
						HostAnnotation:                           namespaceName + "/" + baremetalhostName,
						"cluster.x-k8s.io/cloned-from-name":      "abc",
						"cluster.x-k8s.io/cloned-from-groupkind": infrav1.ClonedFromGroupKind,
					},
				}),
			Cluster:             newCluster(clusterName),
			Secret:              newSecret(),
			ExpectSecretDeleted: false,
			Metal3MachineTemplate: &infrav1.Metal3MachineTemplate{
				TypeMeta: metav1.TypeMeta{
					APIVersion: infrav1.GroupVersion.String(),
					Kind:       "Metal3MachineTemplate",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "abc",
					Namespace: namespaceName,
				},
				Spec: infrav1.Metal3MachineTemplateSpec{
					Template: infrav1.Metal3MachineTemplateResource{
						Spec: infrav1.Metal3MachineSpec{
							AutomatedCleaningMode: infrav1.CleaningModeDisabled,
						},
					},
					NodeReuse: ptr.To(true),
				}},
			FailingResource:     &client.ObjectKey{Namespace: namespaceName, Name: "myMachineSet"},
			ExpectedConsumerRef: consumerRef(),
			ExpectError:         true,
		}),
		Entry("NodeReuse enabled, machine is controlplane, no error expected", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName,
				&bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: consumerRef(),
					Online:      false,
				},
				bmov1alpha1.StateNone,
				&bmov1alpha1.BareMetalHostStatus{
					Provisioning: bmov1alpha1.ProvisionStatus{
						State: bmov1alpha1.StateNone,
					},
				}, false, "metadata", false, "", false),
			Machine: &clusterv1.Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:      machineName,
					Namespace: namespaceName,
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: "controlplane.cluster.x-k8s.io/v1beta2",
							Name:       "test1",
							UID:        "123456789",
							Kind:       "KubeadmControlPlane",
						},
					},
					Labels: map[string]string{
						clusterv1.MachineControlPlaneLabel: "cluster.x-k8s.io/control-plane",
					},
				},
				Spec: clusterv1.MachineSpec{
					Bootstrap: clusterv1.Bootstrap{
						DataSecretName: ptr.To(metal3machineName + "-user-data")},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				&metav1.ObjectMeta{
					Name:      metal3machineName,
					Namespace: namespaceName,
					OwnerReferences: []metav1.OwnerReference{
						{
							Kind:       "KubeadmControlPlane",
							APIVersion: infrav1.GroupVersion.String(),
							Name:       "test1",
							UID:        "2a72b7d2-b5bd-4074-a1fe-7d417bdcd95b",
						},
						{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "Machine",
							Name:       "test1-bwjsg",
							UID:        "070f03fb-b0e1-4863-9d95-7fd681d8d257",
						},
					},
					Labels: map[string]string{
						clusterv1.ClusterNameLabel: clusterName,
					},
					Annotations: map[string]string{
						HostAnnotation:                           namespaceName + "/" + baremetalhostName,
						"cluster.x-k8s.io/cloned-from-name":      "abc",
						"cluster.x-k8s.io/cloned-from-groupkind": infrav1.ClonedFromGroupKind,
					},
				}),
			Cluster:             newCluster(clusterName),
			Secret:              newSecret(),
			ExpectSecretDeleted: false,
			NodeReuseEnabled:    true,
			Metal3MachineTemplate: &infrav1.Metal3MachineTemplate{
				TypeMeta: metav1.TypeMeta{
					APIVersion: infrav1.GroupVersion.String(),
					Kind:       "Metal3MachineTemplate",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "abc",
					Namespace: namespaceName,
				},
				Spec: infrav1.Metal3MachineTemplateSpec{
					Template: infrav1.Metal3MachineTemplateResource{
						Spec: infrav1.Metal3MachineSpec{
							AutomatedCleaningMode: infrav1.CleaningModeDisabled,
						},
					},
					NodeReuse: ptr.To(true),
				}},
			ControlPlane: &controlplanev1.KubeadmControlPlane{
				TypeMeta: metav1.TypeMeta{
					APIVersion: controlplanev1.GroupVersion.String(),
					Kind:       "KubeadmControlPlane",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test1",
					Namespace: namespaceName,
				},
				Spec: controlplanev1.KubeadmControlPlaneSpec{
					MachineTemplate: controlplanev1.KubeadmControlPlaneMachineTemplate{
						Spec: controlplanev1.KubeadmControlPlaneMachineTemplateSpec{
							InfrastructureRef: clusterv1.ContractVersionedObjectReference{
								Kind:     "Metal3MachineTemplate",
								Name:     "abc",
								APIGroup: infrav1.GroupVersion.Group,
							},
						},
					},
				}},
			ExpectedNodeReuseValue: "cp-test1",
			ExpectedConsumerRef: &corev1.ObjectReference{
				Name:       "baremetal-testcluster",
				Namespace:  namespaceName,
				Kind:       "Cluster",
				APIVersion: clusterv1.GroupVersion.String(),
			},
		}),
		Entry("NodeReuse enabled, machine is controlplane, transient error", testCaseDelete{
			Host: newBareMetalHost(baremetalhostName,
				&bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: consumerRef(),
					Online:      false,
				},
				bmov1alpha1.StateNone,
				&bmov1alpha1.BareMetalHostStatus{
					Provisioning: bmov1alpha1.ProvisionStatus{
						State: bmov1alpha1.StateNone,
					},
				}, false, "metadata", false, "", false),
			Machine: &clusterv1.Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:      machineName,
					Namespace: namespaceName,
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: "controlplane.cluster.x-k8s.io/v1beta2",
							Name:       "test1",
							UID:        "123456789",
							Kind:       "KubeadmControlPlane",
						},
					},
					Labels: map[string]string{
						clusterv1.MachineControlPlaneLabel: "cluster.x-k8s.io/control-plane",
					},
				},
				Spec: clusterv1.MachineSpec{
					Bootstrap: clusterv1.Bootstrap{
						DataSecretName: ptr.To(metal3machineName + "-user-data")},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, nil, m3mSecretStatus(),
				&metav1.ObjectMeta{
					Name:      metal3machineName,
					Namespace: namespaceName,
					OwnerReferences: []metav1.OwnerReference{
						{
							Kind:       "KubeadmControlPlane",
							APIVersion: infrav1.GroupVersion.String(),
							Name:       "test1",
							UID:        "2a72b7d2-b5bd-4074-a1fe-7d417bdcd95b",
						},
						{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "Machine",
							Name:       "test1-bwjsg",
							UID:        "070f03fb-b0e1-4863-9d95-7fd681d8d257",
						},
					},
					Labels: map[string]string{
						clusterv1.ClusterNameLabel: clusterName,
					},
					Annotations: map[string]string{
						HostAnnotation:                           namespaceName + "/" + baremetalhostName,
						"cluster.x-k8s.io/cloned-from-name":      "abc",
						"cluster.x-k8s.io/cloned-from-groupkind": infrav1.ClonedFromGroupKind,
					},
				}),
			Cluster:             newCluster(clusterName),
			Secret:              newSecret(),
			ExpectSecretDeleted: false,
			Metal3MachineTemplate: &infrav1.Metal3MachineTemplate{
				TypeMeta: metav1.TypeMeta{
					APIVersion: infrav1.GroupVersion.String(),
					Kind:       "Metal3MachineTemplate",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "abc",
					Namespace: namespaceName,
				},
				Spec: infrav1.Metal3MachineTemplateSpec{
					Template: infrav1.Metal3MachineTemplateResource{
						Spec: infrav1.Metal3MachineSpec{
							AutomatedCleaningMode: infrav1.CleaningModeDisabled,
						},
					},
					NodeReuse: ptr.To(true),
				}},
			ControlPlane: &controlplanev1.KubeadmControlPlane{
				TypeMeta: metav1.TypeMeta{
					APIVersion: controlplanev1.GroupVersion.String(),
					Kind:       "KubeadmControlPlane",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test1",
					Namespace: namespaceName,
				},
				Spec: controlplanev1.KubeadmControlPlaneSpec{
					MachineTemplate: controlplanev1.KubeadmControlPlaneMachineTemplate{
						Spec: controlplanev1.KubeadmControlPlaneMachineTemplateSpec{
							InfrastructureRef: clusterv1.ContractVersionedObjectReference{
								Kind:     "Metal3MachineTemplate",
								Name:     "abc",
								APIGroup: infrav1.GroupVersion.Group,
							},
						},
					},
				}},
			FailingResource:     &client.ObjectKey{Namespace: namespaceName, Name: "test1"},
			ExpectedConsumerRef: consumerRef(),
			ExpectError:         true,
		}),
	)

	// Regression guard for the reverse ordering of the remediation race: Delete()
	// reads the host, then the remediation controller adds its power off
	// annotation, then Delete() releases the host. A write that is not
	// conditional on the resourceVersion would clear ConsumerRef while keeping
	// the unseen annotation, leaving a released host held powered off.
	It("should not release the host from a read taken before a power off annotation was added", func() {
		originalFastTrack := Capm3FastTrack
		Capm3FastTrack = "false"
		DeferCleanup(func() { Capm3FastTrack = originalFastTrack })
		scheme := setupSchemeMm()
		host := &bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:      baremetalhostName,
				Namespace: namespaceName,
			},
			Spec: *bmhSpecBMC(),
			Status: bmov1alpha1.BareMetalHostStatus{
				Provisioning: bmov1alpha1.ProvisionStatus{
					State: bmov1alpha1.StateNone,
				},
			},
		}
		m3m := newMetal3Machine(metal3machineName, m3mSpecAll(), m3mSecretStatus(), m3mObjectMetaWithValidAnnotations())
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(host, m3m, newBMCSecret("mycredentials", false)).Build()
		hostKey := client.ObjectKeyFromObject(host)
		powerOffKey := PowerOffAnnotationPrefix + testRemediationUID

		By("Taking the read Delete() will act on")
		stale := &bmov1alpha1.BareMetalHost{}
		Expect(fakeClient.Get(context.TODO(), hostKey, stale)).To(Succeed())

		By("Adding the power off annotation as the remediation controller does")
		current := stale.DeepCopy()
		current.Annotations = map[string]string{powerOffKey: `{"mode":"hard"}`}
		Expect(fakeClient.Update(context.TODO(), current)).To(Succeed())

		By("Running Delete() with the stale read")
		staleMgr, err := NewMachineManager(staleHostClient{Client: fakeClient, host: stale}, nil, nil,
			newMachine(machineName, nil), m3m.DeepCopy(), logr.Discard())
		Expect(err).NotTo(HaveOccurred())
		err = staleMgr.Delete(context.TODO())
		Expect(err).To(HaveOccurred(), "Delete() must not release the host from a stale read")
		var reconcileErr ReconcileError
		Expect(errors.As(err, &reconcileErr)).To(BeTrue())
		Expect(reconcileErr.IsTransient()).To(BeTrue(), "a conflict should be retried")

		got := &bmov1alpha1.BareMetalHost{}
		Expect(fakeClient.Get(context.TODO(), hostKey, got)).To(Succeed())
		Expect(got.Spec.ConsumerRef).NotTo(BeNil(), "host must stay consumed until the release is based on the latest read")
		Expect(got.Annotations).To(HaveKey(powerOffKey))

		By("Retrying Delete() with a fresh read")
		freshMgr, err := NewMachineManager(fakeClient, nil, nil,
			newMachine(machineName, nil), m3m.DeepCopy(), logr.Discard())
		Expect(err).NotTo(HaveOccurred())
		Expect(freshMgr.Delete(context.TODO())).To(Succeed())

		Expect(fakeClient.Get(context.TODO(), hostKey, got)).To(Succeed())
		Expect(got.Spec.ConsumerRef).To(BeNil(), "host should be released")
		Expect(got.Annotations).NotTo(HaveKey(powerOffKey), "power off annotation should be removed with the release")
	})

	Describe("Test UpdateMachineStatus", func() {
		nic1 := bmov1alpha1.NIC{
			IP: "192.168.1.1",
		}

		nic2 := bmov1alpha1.NIC{
			IP: "172.0.20.2",
		}

		type testCaseUpdateMachineStatus struct {
			Host                  *bmov1alpha1.BareMetalHost
			Machine               *clusterv1.Machine
			ExpectedMachine       clusterv1.Machine
			M3Machine             infrav1.Metal3Machine
			ExpectedFailureDomain string
		}

		DescribeTable("Test UpdateMachineStatus",
			func(tc testCaseUpdateMachineStatus) {
				fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(&tc.M3Machine).Build()

				machineMgr, err := NewMachineManager(fakeClient, nil, nil, tc.Machine,
					&tc.M3Machine, logr.Discard(),
				)
				Expect(err).NotTo(HaveOccurred())

				err = machineMgr.updateMachineStatus(context.TODO(), tc.Host)
				Expect(err).NotTo(HaveOccurred())

				key := client.ObjectKey{
					Name:      tc.M3Machine.ObjectMeta.Name,
					Namespace: tc.M3Machine.ObjectMeta.Namespace,
				}
				m3machine := infrav1.Metal3Machine{}
				err = fakeClient.Get(context.TODO(), key, &m3machine)
				Expect(err).NotTo(HaveOccurred())

				if tc.M3Machine.Status.Addresses != nil {
					for i, address := range tc.ExpectedMachine.Status.Addresses {
						Expect(m3machine.Status.Addresses[i].Address).To(Equal(address.Address))
					}
				}
				Expect(tc.M3Machine.Status.FailureDomain).To(Equal(tc.ExpectedFailureDomain))
			},
			Entry("Machine status updated", testCaseUpdateMachineStatus{
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1, nic2},
						},
					},
				},
				Machine: &clusterv1.Machine{
					ObjectMeta: metav1.ObjectMeta{
						Name:      machineName,
						Namespace: namespaceName,
					},
					Status: clusterv1.MachineStatus{
						Addresses: []clusterv1.MachineAddress{
							{
								Address: "192.168.1.255",
								Type:    "InternalIP",
							},
							{
								Address: "172.0.20.255",
								Type:    "InternalIP",
							},
						},
					},
				},
				M3Machine: infrav1.Metal3Machine{
					ObjectMeta: metav1.ObjectMeta{
						Name:      metal3machineName,
						Namespace: namespaceName,
					},
					TypeMeta: metav1.TypeMeta{
						Kind:       metal3MachineKind,
						APIVersion: clusterv1.GroupVersion.String(),
					},
					Status: infrav1.Metal3MachineStatus{
						Addresses: []clusterv1.MachineAddress{
							{
								Address: "192.168.1.1",
								Type:    "InternalIP",
							},
							{
								Address: "172.0.20.2",
								Type:    "InternalIP",
							},
						},
						Initialization: infrav1.Metal3MachineInitializationStatus{
							Provisioned: ptr.To(true),
						},
					},
				},
				ExpectedMachine: clusterv1.Machine{
					Status: clusterv1.MachineStatus{
						Addresses: []clusterv1.MachineAddress{
							{
								Address: "192.168.1.1",
								Type:    "InternalIP",
							},
							{
								Address: "172.0.20.2",
								Type:    "InternalIP",
							},
						},
					},
				},
			}),
			Entry("Machine status unchanged", testCaseUpdateMachineStatus{
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1, nic2},
						},
					},
				},
				Machine: &clusterv1.Machine{
					ObjectMeta: metav1.ObjectMeta{
						Name:      machineName,
						Namespace: namespaceName,
					},
					Status: clusterv1.MachineStatus{
						Addresses: []clusterv1.MachineAddress{
							{
								Address: "192.168.1.1",
								Type:    "InternalIP",
							},
							{
								Address: "172.0.20.2",
								Type:    "InternalIP",
							},
						},
					},
				},
				M3Machine: infrav1.Metal3Machine{
					ObjectMeta: metav1.ObjectMeta{
						Name:      metal3machineName,
						Namespace: namespaceName,
					},
					TypeMeta: metav1.TypeMeta{
						Kind:       metal3MachineKind,
						APIVersion: clusterv1.GroupVersion.String(),
					},
					Status: infrav1.Metal3MachineStatus{
						Addresses: []clusterv1.MachineAddress{
							{
								Address: "192.168.1.1",
								Type:    "InternalIP",
							},
							{
								Address: "172.0.20.2",
								Type:    "InternalIP",
							},
						},
						Initialization: infrav1.Metal3MachineInitializationStatus{
							Provisioned: ptr.To(true),
						},
					},
				},
				ExpectedMachine: clusterv1.Machine{
					Status: clusterv1.MachineStatus{
						Addresses: []clusterv1.MachineAddress{
							{
								Address: "192.168.1.1",
								Type:    "InternalIP",
							},
							{
								Address: "172.0.20.2",
								Type:    "InternalIP",
							},
						},
					},
				},
			}),
			Entry("Machine status unchanged, status set empty",
				testCaseUpdateMachineStatus{
					Host: &bmov1alpha1.BareMetalHost{},
					Machine: &clusterv1.Machine{
						ObjectMeta: metav1.ObjectMeta{
							Name:      machineName,
							Namespace: namespaceName,
						},
						Status: clusterv1.MachineStatus{},
					},
					M3Machine: infrav1.Metal3Machine{
						ObjectMeta: metav1.ObjectMeta{
							Name:      metal3machineName,
							Namespace: namespaceName,
						},
						TypeMeta: metav1.TypeMeta{
							Kind:       metal3MachineKind,
							APIVersion: clusterv1.GroupVersion.String(),
						},
						Status: infrav1.Metal3MachineStatus{
							Addresses: []clusterv1.MachineAddress{},
							Initialization: infrav1.Metal3MachineInitializationStatus{
								Provisioned: ptr.To(true),
							},
						},
					},
					ExpectedMachine: clusterv1.Machine{
						Status: clusterv1.MachineStatus{},
					},
				},
			),
			Entry("Machine status failureDomain set from the host label",
				testCaseUpdateMachineStatus{
					Host: &bmov1alpha1.BareMetalHost{
						ObjectMeta: metav1.ObjectMeta{
							Labels: map[string]string{FailureDomainLabelName: "rack-1"},
						},
					},
					Machine: &clusterv1.Machine{
						ObjectMeta: metav1.ObjectMeta{
							Name:      machineName,
							Namespace: namespaceName,
						},
					},
					M3Machine: infrav1.Metal3Machine{
						ObjectMeta: metav1.ObjectMeta{
							Name:      metal3machineName,
							Namespace: namespaceName,
						},
						TypeMeta: metav1.TypeMeta{
							Kind:       metal3MachineKind,
							APIVersion: clusterv1.GroupVersion.String(),
						},
					},
					ExpectedFailureDomain: "rack-1",
				},
			),
			Entry("Machine status failureDomain follows the host label, not the assigned failure domain",
				testCaseUpdateMachineStatus{
					Host: &bmov1alpha1.BareMetalHost{
						ObjectMeta: metav1.ObjectMeta{
							Labels: map[string]string{FailureDomainLabelName: "rack-2"},
						},
					},
					Machine: &clusterv1.Machine{
						ObjectMeta: metav1.ObjectMeta{
							Name:      machineName,
							Namespace: namespaceName,
						},
					},
					M3Machine: infrav1.Metal3Machine{
						ObjectMeta: metav1.ObjectMeta{
							Name:      metal3machineName,
							Namespace: namespaceName,
						},
						TypeMeta: metav1.TypeMeta{
							Kind:       metal3MachineKind,
							APIVersion: clusterv1.GroupVersion.String(),
						},
						Spec: infrav1.Metal3MachineSpec{
							FailureDomain: "rack-1",
						},
					},
					ExpectedFailureDomain: "rack-2",
				},
			),
			Entry("Machine status failureDomain cleared when the host has no label",
				testCaseUpdateMachineStatus{
					Host: &bmov1alpha1.BareMetalHost{},
					Machine: &clusterv1.Machine{
						ObjectMeta: metav1.ObjectMeta{
							Name:      machineName,
							Namespace: namespaceName,
						},
					},
					M3Machine: infrav1.Metal3Machine{
						ObjectMeta: metav1.ObjectMeta{
							Name:      metal3machineName,
							Namespace: namespaceName,
						},
						TypeMeta: metav1.TypeMeta{
							Kind:       metal3MachineKind,
							APIVersion: clusterv1.GroupVersion.String(),
						},
						Status: infrav1.Metal3MachineStatus{
							FailureDomain: "rack-1",
						},
					},
					ExpectedFailureDomain: "",
				},
			),
		)
	})

	Describe("Test NodeAddresses", func() {
		nic1 := bmov1alpha1.NIC{
			IP: "192.168.1.1",
		}

		nic2 := bmov1alpha1.NIC{
			IP: "172.0.20.2",
		}

		addr1 := clusterv1.MachineAddress{
			Type:    clusterv1.MachineInternalIP,
			Address: "192.168.1.1",
		}

		addr2 := clusterv1.MachineAddress{
			Type:    clusterv1.MachineInternalIP,
			Address: "172.0.20.2",
		}

		addr3 := clusterv1.MachineAddress{
			Type:    clusterv1.MachineHostName,
			Address: "mygreathost",
		}

		addr4 := clusterv1.MachineAddress{
			Type:    clusterv1.MachineInternalDNS,
			Address: "mygreathost",
		}

		internalIP := func(address string) clusterv1.MachineAddress {
			return clusterv1.MachineAddress{
				Type:    clusterv1.MachineInternalIP,
				Address: address,
			}
		}

		externalIP := func(address string) clusterv1.MachineAddress {
			return clusterv1.MachineAddress{
				Type:    clusterv1.MachineExternalIP,
				Address: address,
			}
		}

		// helper to create a Metal3Machine referring to a metaData secret.
		m3mWithMetaData := func(secretName, secretNamespace string) infrav1.Metal3Machine {
			return infrav1.Metal3Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:      metal3machineName,
					Namespace: namespaceName,
				},
				Status: infrav1.Metal3MachineStatus{
					MetaData: &corev1.SecretReference{
						Name:      secretName,
						Namespace: secretNamespace,
					},
				},
			}
		}

		// helper to create a metaData secret in the Metal3Machine namespace with the
		// given content.
		metaDataSecret := func(name, metaData string) *corev1.Secret {
			return &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      name,
					Namespace: namespaceName,
				},
				Data: map[string][]byte{
					"metaData": []byte(metaData),
				},
			}
		}

		// helper to create a metaData secret with the given key-value pairs.
		metaDataSecretWith := func(name string, data map[string]string) *corev1.Secret {
			metaDataBytes, err := yaml.Marshal(data)
			Expect(err).NotTo(HaveOccurred())
			return metaDataSecret(name, string(metaDataBytes))
		}

		type testCaseNodeAddress struct {
			Machine   clusterv1.Machine
			M3Machine infrav1.Metal3Machine
			Host      *bmov1alpha1.BareMetalHost
			// TestObjects are created before nodeAddresses is called.
			TestObjects []runtime.Object
			// SecretGetError, when set, is returned for every secret read.
			SecretGetError         error
			ExpectedNodeAddresses  []clusterv1.MachineAddress
			ExpectedErrorSubstring string
		}

		DescribeTable("Test NodeAddress",
			func(tc testCaseNodeAddress) {
				clientBuilder := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithRuntimeObjects(tc.TestObjects...)
				if tc.SecretGetError != nil {
					clientBuilder = clientBuilder.WithInterceptorFuncs(interceptor.Funcs{
						Get: func(ctx context.Context, client client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
							if _, ok := obj.(*corev1.Secret); ok {
								return tc.SecretGetError
							}
							return client.Get(ctx, key, obj, opts...)
						},
					})
				}
				machineMgr, err := NewMachineManager(clientBuilder.Build(), nil, nil, &tc.Machine,
					&tc.M3Machine, logr.Discard(),
				)
				Expect(err).NotTo(HaveOccurred())

				nodeAddresses, err := machineMgr.nodeAddresses(context.Background(), tc.Host)
				if tc.ExpectedErrorSubstring != "" {
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring(tc.ExpectedErrorSubstring))
					return
				}
				Expect(err).NotTo(HaveOccurred())
				Expect(nodeAddresses).To(Equal(tc.ExpectedNodeAddresses))
			},
			Entry("One NIC", testCaseNodeAddress{
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{addr1},
			}),
			Entry("Two NICs", testCaseNodeAddress{
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1, nic2},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{addr1, addr2},
			}),
			Entry("Hostname is set", testCaseNodeAddress{
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							Hostname: "mygreathost",
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{addr3, addr4},
			}),
			Entry("Empty Hostname", testCaseNodeAddress{
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							Hostname: "",
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{},
			}),
			Entry("No host at all, so this is a no-op", testCaseNodeAddress{
				Host:                  nil,
				ExpectedNodeAddresses: []clusterv1.MachineAddress{},
			}),
			Entry("Metadata override with InternalIP", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("test-metadata-internal", namespaceName),
				TestObjects: []runtime.Object{metaDataSecretWith("test-metadata-internal", map[string]string{
					MetaDataInternalIPKey: "10.0.0.100",
					"providerid":          "ns/bmh/m3m",
				})},
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{internalIP("10.0.0.100")},
			}),
			Entry("Metadata override with ExternalIP", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("test-metadata-external", namespaceName),
				TestObjects: []runtime.Object{metaDataSecretWith("test-metadata-external", map[string]string{
					MetaDataExternalIPKey: "203.0.113.1",
					"providerid":          "ns/bmh/m3m",
				})},
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{externalIP("203.0.113.1")},
			}),
			Entry("Metadata override with IPv6 InternalIP", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("test-metadata-internal-ipv6", namespaceName),
				TestObjects: []runtime.Object{metaDataSecretWith("test-metadata-internal-ipv6", map[string]string{
					MetaDataInternalIPKey: "fd00::100",
				})},
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{internalIP("fd00::100")},
			}),
			Entry("Metadata override with IPv6 ExternalIP", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("test-metadata-external-ipv6", namespaceName),
				TestObjects: []runtime.Object{metaDataSecretWith("test-metadata-external-ipv6", map[string]string{
					MetaDataExternalIPKey: "2001:db8::1",
				})},
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{externalIP("2001:db8::1")},
			}),
			Entry("Metadata override with both InternalIP and ExternalIP", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("test-metadata-both", namespaceName),
				TestObjects: []runtime.Object{metaDataSecretWith("test-metadata-both", map[string]string{
					MetaDataInternalIPKey: "10.0.0.100",
					MetaDataExternalIPKey: "203.0.113.1",
					"providerid":          "ns/bmh/m3m",
				})},
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1, nic2},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{
					internalIP("10.0.0.100"),
					externalIP("203.0.113.1"),
				},
			}),
			Entry("Metadata override with IPv6 InternalIP and ExternalIP", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("test-metadata-ipv6", namespaceName),
				TestObjects: []runtime.Object{metaDataSecretWith("test-metadata-ipv6", map[string]string{
					MetaDataInternalIPKey: "fd00::100",
					MetaDataExternalIPKey: "2001:db8::1",
				})},
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{
					internalIP("fd00::100"),
					externalIP("2001:db8::1"),
				},
			}),
			Entry("Metadata override with mixed IPv4 InternalIP and IPv6 ExternalIP", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("test-metadata-mixed", namespaceName),
				TestObjects: []runtime.Object{metaDataSecretWith("test-metadata-mixed", map[string]string{
					MetaDataInternalIPKey: "10.0.0.100",
					MetaDataExternalIPKey: "2001:db8::1",
				})},
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{
					internalIP("10.0.0.100"),
					externalIP("2001:db8::1"),
				},
			}),
			Entry("Metadata override keeps the hostname addresses of the BareMetalHost", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("test-metadata-hostname", namespaceName),
				TestObjects: []runtime.Object{metaDataSecretWith("test-metadata-hostname", map[string]string{
					MetaDataInternalIPKey: "10.0.0.100",
					MetaDataExternalIPKey: "203.0.113.1",
				})},
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC:      []bmov1alpha1.NIC{nic1},
							Hostname: "mygreathost",
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{
					internalIP("10.0.0.100"),
					externalIP("203.0.113.1"),
					addr3,
					addr4,
				},
			}),
			Entry("Metadata override with nil host", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("test-metadata-nohost", namespaceName),
				TestObjects: []runtime.Object{metaDataSecretWith("test-metadata-nohost", map[string]string{
					MetaDataInternalIPKey: "10.0.0.100",
				})},
				Host:                  nil,
				ExpectedNodeAddresses: []clusterv1.MachineAddress{internalIP("10.0.0.100")},
			}),
			Entry("Metadata secret is looked up in the Metal3Machine namespace", testCaseNodeAddress{
				// The namespace of the reference is disregarded, cross-namespace
				// references are not allowed for the metaData secret.
				M3Machine: m3mWithMetaData("test-metadata-namespace", "another-namespace"),
				TestObjects: []runtime.Object{metaDataSecretWith("test-metadata-namespace", map[string]string{
					MetaDataInternalIPKey: "10.0.0.100",
				})},
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{internalIP("10.0.0.100")},
			}),
			Entry("Metadata ref exists but secret missing falls back to BMH", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("nonexistent-secret", namespaceName),
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{addr1},
			}),
			Entry("Metadata secret without metaData key falls back to BMH", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("test-metadata-empty", namespaceName),
				TestObjects: []runtime.Object{
					&corev1.Secret{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "test-metadata-empty",
							Namespace: namespaceName,
						},
						Data: map[string][]byte{
							"networkData": []byte("links: []\n"),
						},
					},
				},
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{addr1},
			}),
			Entry("Metadata with no InternalIP or ExternalIP falls back to BMH", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("test-metadata-noop", namespaceName),
				TestObjects: []runtime.Object{metaDataSecretWith("test-metadata-noop", map[string]string{
					"providerid": "ns/bmh/m3m",
				})},
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{addr1},
			}),
			Entry("Metadata with empty InternalIP falls back to BMH", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("test-metadata-blank", namespaceName),
				TestObjects: []runtime.Object{metaDataSecretWith("test-metadata-blank", map[string]string{
					MetaDataInternalIPKey: "",
				})},
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{addr1},
			}),
			Entry("Malformed metadata falls back to BMH", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("test-metadata-bad", namespaceName),
				TestObjects: []runtime.Object{
					metaDataSecret("test-metadata-bad", "\t: not valid yaml"),
				},
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC:      []bmov1alpha1.NIC{nic1},
							Hostname: "mygreathost",
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{addr1, addr3, addr4},
			}),
			Entry("Metadata that is not a mapping falls back to BMH", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("test-metadata-list", namespaceName),
				TestObjects: []runtime.Object{
					metaDataSecret("test-metadata-list", "- InternalIP: 10.0.0.100\n"),
				},
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{addr1},
			}),
			Entry("Metadata with non-string InternalIP/ExternalIP falls back to BMH", testCaseNodeAddress{
				M3Machine: m3mWithMetaData("test-metadata-non-string", namespaceName),
				TestObjects: []runtime.Object{
					// InternalIP is a list, ExternalIP is a number; both should be
					// ignored and the addresses derived from the BMH NICs.
					metaDataSecret("test-metadata-non-string",
						"InternalIP:\n  - 10.0.0.100\nExternalIP: 42\nnested:\n  key: value\n"),
				},
				Host: &bmov1alpha1.BareMetalHost{
					Status: bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							NIC: []bmov1alpha1.NIC{nic1},
						},
					},
				},
				ExpectedNodeAddresses: []clusterv1.MachineAddress{addr1},
			}),
			Entry("Metadata secret that cannot be read returns an error", testCaseNodeAddress{
				M3Machine:              m3mWithMetaData("test-metadata-error", namespaceName),
				SecretGetError:         errors.New("simulated get failure"),
				ExpectedErrorSubstring: "failed to get metaData secret " + namespaceName + "/test-metadata-error",
			}),
		)
	})

	Describe("Test SetNodeProviderID", func() {
		s := runtime.NewScheme()
		err := clusterv1.AddToScheme(s)
		if err != nil {
			log.Printf("AddToScheme failed: %v", err)
		}
		err = bmov1alpha1.AddToScheme(s)
		if err != nil {
			log.Printf("AddToScheme failed: %v", err)
		}

		type testCaseSetNodePoviderID struct {
			TargetObjects        []runtime.Object
			M3MHasHostAnnotation bool
			HostID               string
			ExpectedError        bool
			ExpectedProviderID   string
		}
	})

	Describe("Test SetProviderIDFromNodeLabel errors", func() {
		host := &bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:      baremetalhostName,
				Namespace: namespaceName,
				UID:       defaultBMHUID,
			},
		}
		nodeWithLabel := func(name, providerID string) *corev1.Node {
			return &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name:   name,
					Labels: map[string]string{ProviderLabelPrefix: string(defaultBMHUID)},
				},
				Spec: corev1.NodeSpec{ProviderID: providerID},
			}
		}

		type testCaseSetProviderIDFromNodeLabelError struct {
			Nodes                 []runtime.Object
			ExpectedErrorMessages []string
		}

		DescribeTable("Test SetProviderIDFromNodeLabel error messages",
			func(tc testCaseSetProviderIDFromNodeLabelError) {
				fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(host).Build()
				corev1Client := clientfake.NewSimpleClientset(tc.Nodes...).CoreV1()
				clientGetter := func(_ context.Context, _ client.Client, _ *clusterv1.Cluster) (clientcorev1.CoreV1Interface, error) {
					return corev1Client, nil
				}
				m3m := newMetal3Machine(metal3machineName, nil, nil, m3mObjectMetaWithValidAnnotations())
				machineMgr, err := NewMachineManager(fakeClient, nil, nil, &clusterv1.Machine{}, m3m, logr.Discard())
				Expect(err).NotTo(HaveOccurred())

				success, err := machineMgr.SetProviderIDFromNodeLabel(context.TODO(), clientGetter)
				Expect(success).To(BeFalse())
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).NotTo(ContainSubstring("%!"))
				for _, msg := range tc.ExpectedErrorMessages {
					Expect(err.Error()).To(ContainSubstring(msg))
				}
				Expect(m3m.Spec.ProviderID).To(BeEmpty())
			},
			Entry("Should report the Node and ProviderIDs when the Node uses an unsupported ProviderID format",
				testCaseSetProviderIDFromNodeLabelError{
					Nodes: []runtime.Object{nodeWithLabel("node-0", "unsupported://node-0")},
					ExpectedErrorMessages: []string{
						"node-0",
						"unsupported://node-0",
						ProviderID,
					},
				},
			),
			Entry("Should report the Nodes when multiple Nodes have the same label",
				testCaseSetProviderIDFromNodeLabelError{
					Nodes: []runtime.Object{
						nodeWithLabel("node-0", ""),
						nodeWithLabel("node-1", ""),
					},
					ExpectedErrorMessages: []string{
						"node-0",
						"node-1",
					},
				},
			),
		)
	})

	type testCaseGetUserDataSecretName struct {
		Machine     *clusterv1.Machine
		M3Machine   *infrav1.Metal3Machine
		BMHost      *bmov1alpha1.BareMetalHost
		Secret      *corev1.Secret
		ExpectError bool
	}

	DescribeTable("Test getUserDataSecretName function",
		func(tc testCaseGetUserDataSecretName) {
			objects := []client.Object{
				tc.M3Machine,
				tc.Machine,
			}
			if tc.Secret != nil {
				objects = append(objects, tc.Secret)
			}
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(objects...).Build()

			machineMgr, err := NewMachineManager(fakeClient, nil, nil, tc.Machine,
				tc.M3Machine, logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			err = machineMgr.getUserDataSecretName(context.TODO())
			if tc.ExpectError {
				Expect(err).To(HaveOccurred())
				return
			}
			Expect(err).NotTo(HaveOccurred())

			// Expect the reference to the secret to be passed through
			if tc.Machine.Spec.Bootstrap.DataSecretName != nil &&
				tc.Machine.Namespace == tc.BMHost.Namespace {
				Expect(tc.M3Machine.Status.UserData.Name).To(Equal(
					*tc.Machine.Spec.Bootstrap.DataSecretName,
				))
				Expect(tc.M3Machine.Status.UserData.Namespace).To(Equal(
					tc.BMHost.Namespace,
				))
			}

			// if we had to create an additional secret (dataSecretName not set)
			if tc.Machine.Spec.Bootstrap.DataSecretName == nil {

				Expect(tc.M3Machine.Status.UserData.Name).To(Equal(
					tc.M3Machine.Name + "-user-data",
				))
				Expect(tc.M3Machine.Status.UserData.Namespace).To(Equal(
					tc.M3Machine.Namespace,
				))
				tmpBootstrapSecret := corev1.Secret{}
				key := client.ObjectKey{
					Name:      tc.M3Machine.Status.UserData.Name,
					Namespace: tc.M3Machine.Namespace,
				}
				err = fakeClient.Get(context.TODO(), key, &tmpBootstrapSecret)
				Expect(err).NotTo(HaveOccurred())
				Expect(string(tmpBootstrapSecret.Data["userData"])).To(Equal("FooBar\n"))
				Expect(len(tmpBootstrapSecret.OwnerReferences)).To(BeEquivalentTo(1))
				Expect(tmpBootstrapSecret.OwnerReferences[0].APIVersion).
					To(Equal(tc.M3Machine.APIVersion))
				Expect(tmpBootstrapSecret.OwnerReferences[0].Kind).
					To(Equal(tc.M3Machine.Kind))
				Expect(tmpBootstrapSecret.OwnerReferences[0].Name).
					To(Equal(tc.M3Machine.Name))
				Expect(tmpBootstrapSecret.OwnerReferences[0].UID).
					To(Equal(tc.M3Machine.UID))
				Expect(*tmpBootstrapSecret.OwnerReferences[0].Controller).
					To(BeTrue())
			}
		},
		Entry("Secret set in Machine", testCaseGetUserDataSecretName{
			Secret: &corev1.Secret{
				TypeMeta: metav1.TypeMeta{
					Kind:       "Secret",
					APIVersion: "v1",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "Foobar",
					Namespace: namespaceName,
				},
				Data: map[string][]byte{
					"value": []byte("FooBar\n"),
				},
				Type: "Opaque",
			},
			Machine: &clusterv1.Machine{
				ObjectMeta: testObjectMeta("", namespaceName, ""),
				Spec: clusterv1.MachineSpec{
					Bootstrap: clusterv1.Bootstrap{
						DataSecretName: ptr.To("Foobar"),
					},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, nil, nil, nil),
			BMHost:    newBareMetalHost(baremetalhostName, nil, bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
		}),
		Entry("Secret set in Machine, different namespace", testCaseGetUserDataSecretName{
			Secret: &corev1.Secret{
				TypeMeta: metav1.TypeMeta{
					Kind:       "Secret",
					APIVersion: "v1",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "Foobar",
					Namespace: "myns2",
				},
				Data: map[string][]byte{
					"value": []byte("FooBar\n"),
				},
				Type: "Opaque",
			},
			Machine: &clusterv1.Machine{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "myns2",
				},
				Spec: clusterv1.MachineSpec{
					Bootstrap: clusterv1.Bootstrap{
						DataSecretName: ptr.To("Foobar"),
					},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, nil, nil, nil),
			BMHost:    newBareMetalHost(baremetalhostName, nil, bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
		}),
		Entry("Secret in other namespace set in Machine", testCaseGetUserDataSecretName{
			Secret: &corev1.Secret{
				TypeMeta: metav1.TypeMeta{
					Kind:       "Secret",
					APIVersion: "v1",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "Foobar",
					Namespace: "def",
				},
				Data: map[string][]byte{
					"value": []byte("FooBar\n"),
				},
				Type: "Opaque",
			},
			Machine: &clusterv1.Machine{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "myns2",
				},
				Spec: clusterv1.MachineSpec{
					Bootstrap: clusterv1.Bootstrap{
						ConfigRef: clusterv1.ContractVersionedObjectReference{
							Name: "abc",
						},
						DataSecretName: ptr.To("Foobar"),
					},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, nil, nil, nil),
			BMHost:    newBareMetalHost(baremetalhostName, nil, bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
		}),
		Entry("UserDataSecretName set in Machine, secret exists", testCaseGetUserDataSecretName{
			Secret: newSecret(),
			Machine: &clusterv1.Machine{
				ObjectMeta: testObjectMeta("", namespaceName, ""),
				Spec: clusterv1.MachineSpec{
					Bootstrap: clusterv1.Bootstrap{
						DataSecretName: ptr.To("test-data-secret-name"),
					},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, nil, nil, nil),
			BMHost:    newBareMetalHost(baremetalhostName, nil, bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
		}),
		Entry("UserDataSecretName set in Machine, no secret", testCaseGetUserDataSecretName{
			Machine: &clusterv1.Machine{
				ObjectMeta: testObjectMeta("", namespaceName, ""),
				Spec: clusterv1.MachineSpec{
					Bootstrap: clusterv1.Bootstrap{
						DataSecretName: ptr.To("test-data-secret-name"),
					},
				},
			},
			M3Machine: newMetal3Machine(metal3machineName, nil, nil, nil),
			BMHost:    newBareMetalHost(baremetalhostName, nil, bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
		}),
		Entry("User data has explicit alternate namespace", testCaseGetUserDataSecretName{
			Machine: &clusterv1.Machine{
				ObjectMeta: testObjectMeta("", namespaceName, ""),
			},
			M3Machine: newMetal3Machine(metal3machineName, &infrav1.Metal3MachineSpec{
				UserData: &corev1.SecretReference{
					Name:      "foreign-secret",
					Namespace: "other-ns",
				},
			}, nil, nil),
			BMHost:      newBareMetalHost(baremetalhostName, nil, bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
			ExpectError: true,
		}),
	)

	type testCaseAssociate struct {
		Machine             *clusterv1.Machine
		Host                *bmov1alpha1.BareMetalHost
		M3Machine           *infrav1.Metal3Machine
		BMCSecret           *corev1.Secret
		DataTemplate        *infrav1.Metal3DataTemplate
		Data                *infrav1.Metal3Data
		ExpectRequeue       bool
		ExpectClusterLabel  bool
		FallbackDisabled    bool
		ExpectFDWaitError   bool
		FailureDomainMapped bool
	}

	DescribeTable("Test Associate function",
		func(tc testCaseAssociate) {
			EnableFailureDomainFallback = !tc.FallbackDisabled
			DeferCleanup(func() { EnableFailureDomainFallback = true })
			objects := []client.Object{
				tc.M3Machine,
				tc.Machine,
			}
			if tc.Host != nil {
				objects = append(objects, tc.Host)
			}
			if tc.DataTemplate != nil {
				objects = append(objects, tc.DataTemplate)
			}
			if tc.Data != nil {
				objects = append(objects, tc.Data)
			}
			if tc.BMCSecret != nil {
				objects = append(objects, tc.BMCSecret)
			}
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(objects...).Build()

			machineMgr, err := NewMachineManager(fakeClient, nil, nil, tc.Machine,
				tc.M3Machine, logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())
			machineMgr.SetFailureDomainMapped(tc.FailureDomainMapped)

			_, err = machineMgr.Associate(context.TODO())
			if tc.ExpectRequeue {
				var reconcileError ReconcileError
				ok := errors.As(err, &reconcileError)
				log.Println(RootCause(err))
				Expect(ok).To(BeTrue())
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
			if tc.ExpectFDWaitError {
				Expect(errors.Is(err, ErrNoAvailableHostInFailureDomain)).To(BeTrue())
				Expect(err.Error()).To(ContainSubstring("my-fd-1"))
				return
			}

			if tc.Host == nil {
				return
			}
			// get the saved host
			savedHost := bmov1alpha1.BareMetalHost{}
			err = fakeClient.Get(context.TODO(),
				client.ObjectKey{
					Name:      tc.Host.Name,
					Namespace: tc.Host.Namespace,
				},
				&savedHost,
			)
			Expect(err).NotTo(HaveOccurred())
			if tc.ExpectClusterLabel {
				// get the BMC credential
				savedCred := corev1.Secret{}
				err = fakeClient.Get(context.TODO(),
					client.ObjectKey{
						Name:      savedHost.Spec.BMC.CredentialsName,
						Namespace: savedHost.Namespace,
					},
					&savedCred,
				)
				Expect(err).NotTo(HaveOccurred())
				Expect(savedHost.Labels[clusterv1.ClusterNameLabel]).To(Equal(tc.Machine.Spec.ClusterName))
				Expect(savedCred.Labels[clusterv1.ClusterNameLabel]).To(Equal(tc.Machine.Spec.ClusterName))
			}
		},
		Entry("Associate empty machine, Metal3 machine spec nil",
			testCaseAssociate{
				Machine: newMachine("", nil),
				M3Machine: newMetal3Machine(metal3machineName, nil, nil,
					m3mObjectMetaWithValidAnnotations(),
				),
				Host: newBareMetalHost(baremetalhostName, nil, bmov1alpha1.StateNone, nil,
					false, "metadata", false, "", false,
				),
				ExpectRequeue: false,
			},
		),
		Entry("Associate empty machine, Metal3 machine spec set",
			testCaseAssociate{
				Machine: newMachine("", nil),
				M3Machine: newMetal3Machine(metal3machineName, m3mSpecAll(), nil,
					m3mObjectMetaWithValidAnnotations(),
				),
				Host: newBareMetalHost(baremetalhostName, bmhSpecBMC(), bmov1alpha1.StateNone, nil,
					false, "metadata", false, "", false,
				),
				BMCSecret:     newBMCSecret("mycredentials", false),
				ExpectRequeue: false,
			},
		),
		Entry("Associate empty machine, host empty, Metal3 machine spec set",
			testCaseAssociate{
				Machine: newMachine("", nil),
				M3Machine: newMetal3Machine(metal3machineName, m3mSpecAll(), nil,
					m3mObjectMetaWithValidAnnotations(),
				),
				Host:          newBareMetalHost("", nil, bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
				ExpectRequeue: true,
			},
		),
		Entry("Associate machine, annotated host claimed by another consumer, requeue",
			testCaseAssociate{
				Machine: newMachine("", nil),
				M3Machine: newMetal3Machine(metal3machineName, m3mSpecAll(), nil,
					m3mObjectMetaWithValidAnnotations(),
				),
				Host: newBareMetalHost(baremetalhostName, bmhSpecSomeImg(), bmov1alpha1.StateNone, nil,
					false, "metadata", false, "", false,
				),
				ExpectRequeue: true,
			},
		),
		Entry("Associate machine, host nil, Metal3 machine spec set, requeue",
			testCaseAssociate{
				Machine: newMachine("myUniqueMachine", nil),
				M3Machine: newMetal3Machine(metal3machineName, m3mSpecAll(), nil,
					m3mObjectMetaWithValidAnnotations(),
				),
				Host:          nil,
				ExpectRequeue: true,
			},
		),
		Entry("Associate machine, no host in failure domain, fallback disabled, requeue with FD error",
			testCaseAssociate{
				Machine: newMachine("myUniqueMachine", nil),
				M3Machine: func() *infrav1.Metal3Machine {
					spec := m3mSpecAll()
					spec.FailureDomain = "my-fd-1"
					return newMetal3Machine(metal3machineName, spec, nil,
						m3mObjectMetaNoAnnotations(),
					)
				}(),
				Host:              newBareMetalHost(baremetalhostName, bmhSpecBMC(), bmov1alpha1.StateAvailable, &bmov1alpha1.BareMetalHostStatus{}, false, "metadata", false, "", false),
				FallbackDisabled:  true,
				ExpectRequeue:     true,
				ExpectFDWaitError: true,
			},
		),
		Entry("Associate machine, no hosts at all, fallback disabled, requeue with FD error",
			testCaseAssociate{
				Machine: newMachine("myUniqueMachine", nil),
				M3Machine: func() *infrav1.Metal3Machine {
					spec := m3mSpecAll()
					spec.FailureDomain = "my-fd-1"
					return newMetal3Machine(metal3machineName, spec, nil,
						m3mObjectMetaNoAnnotations(),
					)
				}(),
				Host:              nil,
				FallbackDisabled:  true,
				ExpectRequeue:     true,
				ExpectFDWaitError: true,
			},
		),
		Entry("Associate machine, host outside FD, fallback enabled but machine has FD-mapped dataTemplate, requeue with FD error",
			testCaseAssociate{
				Machine: newMachine("myUniqueMachine", nil),
				M3Machine: func() *infrav1.Metal3Machine {
					spec := m3mSpecAll()
					spec.FailureDomain = "my-fd-1"
					return newMetal3Machine(metal3machineName, spec, nil,
						m3mObjectMetaNoAnnotations(),
					)
				}(),
				Host:                newBareMetalHost(baremetalhostName, bmhSpecBMC(), bmov1alpha1.StateAvailable, &bmov1alpha1.BareMetalHostStatus{}, false, "metadata", false, "", false),
				FailureDomainMapped: true,
				ExpectRequeue:       true,
				ExpectFDWaitError:   true,
			},
		),
		Entry("Associate machine, host set, Metal3 machine spec set, set clusterLabel",
			testCaseAssociate{
				Machine:            newMachine(machineName, nil),
				M3Machine:          newMetal3Machine(metal3machineName, m3mSpecAll(), nil, nil),
				Host:               newBareMetalHost(baremetalhostName, bmhSpecBMC(), bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
				BMCSecret:          newBMCSecret("mycredentials", false),
				ExpectClusterLabel: true,
				ExpectRequeue:      false,
			},
		),
		Entry("Associate machine with DataTemplate missing",
			testCaseAssociate{
				Machine: newMachine(machineName, nil),
				M3Machine: newMetal3Machine(metal3machineName,
					&infrav1.Metal3MachineSpec{
						DataTemplate: &infrav1.Metal3ObjectRef{
							Name:      "abcd",
							Namespace: namespaceName,
						},
						UserData: &corev1.SecretReference{
							Name:      metal3machineName + "-user-data",
							Namespace: namespaceName,
						},
						Image: infrav1.Image{
							URL:        testImageURL,
							Checksum:   ptr.To(testImageChecksumURL),
							DiskFormat: testImageDiskFormat,
						},
					}, nil, nil,
				),
				Host:               newBareMetalHost(baremetalhostName, bmhSpecBMC(), bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
				BMCSecret:          newBMCSecret("mycredentials", false),
				ExpectClusterLabel: true,
				ExpectRequeue:      false,
			},
		),
		Entry("Associate machine with DataTemplate and Data ready",
			testCaseAssociate{
				Machine: newMachine(machineName, nil),
				M3Machine: newMetal3Machine(metal3machineName,
					&infrav1.Metal3MachineSpec{
						DataTemplate: &infrav1.Metal3ObjectRef{
							Name:      "abcd",
							Namespace: namespaceName,
						},
						UserData: &corev1.SecretReference{
							Name:      metal3machineName + "-user-data",
							Namespace: namespaceName,
						},
						Image: infrav1.Image{
							URL:        testImageURL,
							Checksum:   ptr.To(testImageChecksumURL),
							DiskFormat: testImageDiskFormat,
						},
					}, &infrav1.Metal3MachineStatus{
						RenderedData: &infrav1.Metal3ObjectRef{Name: "abcd-0", Namespace: namespaceName},
					}, nil,
				),
				Host:      newBareMetalHost(baremetalhostName, bmhSpecBMC(), bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
				BMCSecret: newBMCSecret("mycredentials", false),
				Data: &infrav1.Metal3Data{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "abcd-0",
						Namespace: namespaceName,
					},
					Spec: infrav1.Metal3DataSpec{
						MetaData: &corev1.SecretReference{
							Name: "metadata",
						},
						NetworkData: &corev1.SecretReference{
							Name: "networkdata",
						},
					},
					Status: infrav1.Metal3DataStatus{
						Ready: ptr.To(true),
					},
				},
				ExpectClusterLabel: true,
				ExpectRequeue:      false,
			},
		),
	)

	DescribeTable("Reject concurrent BareMetalHost claims",
		func(hostSpec *bmov1alpha1.BareMetalHostSpec, annotated bool, expectedRequeue time.Duration,
			run func(context.Context, *MachineManager) error) {
			ctx := context.TODO()
			host := newBareMetalHost(baremetalhostName, hostSpec,
				bmov1alpha1.StateAvailable, &bmov1alpha1.BareMetalHostStatus{}, false, "metadata", false, "", false)
			m3Machine := newMetal3Machine(metal3machineName, nil, nil, m3mObjectMetaWithValidAnnotations())
			machine := newMachine(machineName, nil)
			if !annotated {
				delete(m3Machine.Annotations, HostAnnotation)
			}
			competingConsumer := consumerRef()
			competingConsumer.Name = "another-machine"
			claimInjected := false
			claimHost := func(ctx context.Context, c client.WithWatch) error {
				if claimInjected {
					return nil
				}
				currentHost := &bmov1alpha1.BareMetalHost{}
				if err := c.Get(ctx, client.ObjectKeyFromObject(host), currentHost); err != nil {
					return err
				}
				currentHost.Spec.ConsumerRef = competingConsumer.DeepCopy()
				if err := c.Update(ctx, currentHost); err != nil {
					return err
				}
				claimInjected = true
				return nil
			}
			var hostPatchTypes []types.PatchType
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).
				WithObjects(host, m3Machine, machine).WithInterceptorFuncs(interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if err := c.Get(ctx, key, obj, opts...); err != nil {
						return err
					}
					if _, ok := obj.(*bmov1alpha1.BareMetalHost); ok && annotated {
						return claimHost(ctx, c)
					}
					return nil
				},
				List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					if err := c.List(ctx, list, opts...); err != nil {
						return err
					}
					if _, ok := list.(*bmov1alpha1.BareMetalHostList); ok && !annotated {
						return claimHost(ctx, c)
					}
					return nil
				},
				Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
					if _, ok := obj.(*bmov1alpha1.BareMetalHost); ok {
						hostPatchTypes = append(hostPatchTypes, patch.Type())
					}
					return c.Patch(ctx, obj, patch, opts...)
				},
			}).Build()
			machineMgr, err := NewMachineManager(fakeClient, nil, nil, machine, m3Machine, logr.Discard())
			Expect(err).NotTo(HaveOccurred())

			err = run(ctx, machineMgr)
			Expect(claimInjected).To(BeTrue())
			// A merge patch keeps host fields unknown to the vendored API.
			Expect(hostPatchTypes).To(Equal([]types.PatchType{types.MergePatchType}))
			var reconcileError ReconcileError
			Expect(errors.As(err, &reconcileError)).To(BeTrue())
			Expect(reconcileError.IsTransient()).To(BeTrue())
			Expect(reconcileError.GetRequeueAfter()).To(Equal(expectedRequeue))
			Expect(apierrors.IsConflict(err)).To(BeTrue())
			savedHost := &bmov1alpha1.BareMetalHost{}
			Expect(fakeClient.Get(ctx, client.ObjectKeyFromObject(host), savedHost)).To(Succeed())
			Expect(savedHost.Spec.ConsumerRef).To(Equal(competingConsumer))
		},
		Entry("Associate preserves a claim made after listing available hosts",
			&bmov1alpha1.BareMetalHostSpec{}, false, requeueAfter,
			func(ctx context.Context, m *MachineManager) error {
				_, err := m.Associate(ctx)
				return err
			}),
		Entry("Update preserves a claim made after reading the annotated host",
			&bmov1alpha1.BareMetalHostSpec{}, true, requeueAfter,
			func(ctx context.Context, m *MachineManager) error { return m.Update(ctx) }),
		Entry("Delete preserves a claim made after reading the host to deprovision",
			bmhSpec(), true, time.Duration(0),
			func(ctx context.Context, m *MachineManager) error { return m.Delete(ctx) }),
		Entry("Delete preserves a claim made after reading the host to release",
			bmhSpecNoImg(), true, time.Duration(0),
			func(ctx context.Context, m *MachineManager) error { return m.Delete(ctx) }),
	)

	type testCaseUpdate struct {
		Machine               *clusterv1.Machine
		Host                  *bmov1alpha1.BareMetalHost
		M3Machine             *infrav1.Metal3Machine
		ExpectError           bool
		ExpectedFailureDomain string
	}

	DescribeTable("Test consumer reference matching",
		func(apiVersion, name, namespace, kind string, matches bool) {
			ref := &corev1.ObjectReference{
				APIVersion: apiVersion,
				Name:       name,
				Namespace:  namespace,
				Kind:       kind,
			}
			machine := newMetal3Machine(metal3machineName, nil, nil, nil)
			Expect(consumerRefMatches(ref, machine)).To(Equal(matches))
		},
		Entry("accepts a legacy empty version", "", metal3machineName, namespaceName, metal3MachineKind, true),
		Entry("accepts a different version of the same group", infrav1.GroupVersion.Group+"/v1beta1", metal3machineName, namespaceName, metal3MachineKind, true),
		Entry("rejects a foreign group", "foreign.example/v1", metal3machineName, namespaceName, metal3MachineKind, false),
		Entry("rejects a core API version", "v1", metal3machineName, namespaceName, metal3MachineKind, false),
		Entry("rejects a malformed version", "foreign/v1/extra", metal3machineName, namespaceName, metal3MachineKind, false),
		Entry("rejects a different name with an empty version", "", "another-machine", namespaceName, metal3MachineKind, false),
		Entry("rejects a different namespace with an empty version", "", metal3machineName, "another-namespace", metal3MachineKind, false),
		Entry("rejects a different kind with an empty version", "", metal3machineName, namespaceName, "Machine", false),
	)

	DescribeTable("Test Update function",
		func(tc testCaseUpdate) {
			objects := []client.Object{
				tc.Host,
				tc.M3Machine,
				tc.Machine,
			}
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(objects...).Build()

			machineMgr, err := NewMachineManager(fakeClient, nil, nil, tc.Machine,
				tc.M3Machine, logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			err = machineMgr.Update(context.TODO())
			if tc.ExpectError {
				Expect(err).To(HaveOccurred())
				Expect(err).To(BeAssignableToTypeOf(ReconcileError{}))
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
			Expect(tc.M3Machine.Status.FailureDomain).To(Equal(tc.ExpectedFailureDomain))
			Expect(tc.M3Machine.Annotations).To(HaveKeyWithValue(HostAnnotation, namespaceName+"/"+baremetalhostName))
			if tc.ExpectError {
				savedHost := &bmov1alpha1.BareMetalHost{}
				Expect(fakeClient.Get(context.TODO(), client.ObjectKeyFromObject(tc.Host), savedHost)).To(Succeed())
				Expect(savedHost).To(Equal(tc.Host))
			} else {
				savedHost := &bmov1alpha1.BareMetalHost{}
				Expect(fakeClient.Get(context.TODO(), client.ObjectKeyFromObject(tc.Host), savedHost)).To(Succeed())
				Expect(savedHost.Spec.ConsumerRef).To(Equal(consumerRef()))
			}
		},
		Entry("Update machine", testCaseUpdate{
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, nil,
				m3mObjectMetaWithValidAnnotations(),
			),
			Host: newBareMetalHost(baremetalhostName, nil, bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
		}),
		Entry("Update machine, DataTemplate missing", testCaseUpdate{
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, &infrav1.Metal3MachineSpec{
				DataTemplate: &infrav1.Metal3ObjectRef{
					Name: "abcd",
				},
			}, nil,
				m3mObjectMetaWithValidAnnotations(),
			),
			Host:        newBareMetalHost(baremetalhostName, nil, bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
			ExpectError: true,
		}),
		Entry("Update machine, matching consumer reference", testCaseUpdate{
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, nil,
				m3mObjectMetaWithValidAnnotations(),
			),
			Host: newBareMetalHost(baremetalhostName, bmhSpecNoImg(), bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
		}),
		Entry("Update machine repairs legacy consumer reference without an API version", testCaseUpdate{
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, nil,
				m3mObjectMetaWithValidAnnotations(),
			),
			Host: func() *bmov1alpha1.BareMetalHost {
				host := newBareMetalHost(baremetalhostName, bmhSpecNoImg(), bmov1alpha1.StateNone, nil, false, "metadata", false, "", false)
				host.Spec.ConsumerRef.APIVersion = ""
				return host
			}(),
		}),
		Entry("Update machine rejects matching consumer identity from a foreign API group", testCaseUpdate{
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, nil,
				m3mObjectMetaWithValidAnnotations(),
			),
			Host: func() *bmov1alpha1.BareMetalHost {
				host := newBareMetalHost(baremetalhostName, bmhSpecNoImg(), bmov1alpha1.StateNone, nil, false, "metadata", false, "", false)
				host.Spec.ConsumerRef.APIVersion = "foreign.example/v1"
				return host
			}(),
			ExpectError: true,
		}),
		Entry("Update machine, waits for annotated host claimed by another consumer", testCaseUpdate{
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil,
				&infrav1.Metal3MachineStatus{FailureDomain: "rack-1"},
				m3mObjectMetaWithValidAnnotations(),
			),
			Host:        newBareMetalHost(baremetalhostName, bmhSpecSomeImg(), bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
			ExpectError: true,
		}),
		Entry("Update machine, host label reported in status failureDomain", testCaseUpdate{
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil, nil,
				m3mObjectMetaWithValidAnnotations(),
			),
			Host: func() *bmov1alpha1.BareMetalHost {
				host := newBareMetalHost(baremetalhostName, nil, bmov1alpha1.StateNone, nil, false, "metadata", false, "", false)
				host.Labels = map[string]string{FailureDomainLabelName: "rack-1"}
				return host
			}(),
			ExpectedFailureDomain: "rack-1",
		}),
		Entry("Update machine, annotated host missing clears status failureDomain", testCaseUpdate{
			Machine: newMachine(machineName, nil),
			M3Machine: newMetal3Machine(metal3machineName, nil,
				&infrav1.Metal3MachineStatus{FailureDomain: "rack-1"},
				m3mObjectMetaWithValidAnnotations(),
			),
			Host:                  newBareMetalHost("other-host", nil, bmov1alpha1.StateNone, nil, false, "metadata", false, "", false),
			ExpectError:           true,
			ExpectedFailureDomain: "",
		}),
	)

	type testCaseM3MetaData struct {
		M3Machine                            *infrav1.Metal3Machine
		Machine                              *clusterv1.Machine
		DataClaim                            *infrav1.Metal3DataClaim
		Data                                 *infrav1.Metal3Data
		ExpectError                          bool
		ExpectRequeue                        bool
		ExpectDataStatus                     bool
		ExpectMetal3DataReadyCondition       bool
		ExpectMetal3DataReadyConditionStatus bool
		ExpectSecretStatus                   bool
		expectClaim                          bool
	}

	DescribeTable("Test AssociateM3MetaData",
		func(tc testCaseM3MetaData) {
			objects := []client.Object{}
			if tc.DataClaim != nil {
				objects = append(objects, tc.DataClaim)
			}
			fakeCleint := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(objects...).Build()
			machineMgr, err := NewMachineManager(fakeCleint, nil, nil, tc.Machine, tc.M3Machine,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			err = machineMgr.AssociateM3Metadata(context.TODO())
			if tc.ExpectError || tc.ExpectRequeue {
				Expect(err).To(HaveOccurred())
				if tc.ExpectRequeue {
					Expect(err).To(BeAssignableToTypeOf(ReconcileError{}))
				} else {
					Expect(err).NotTo(BeAssignableToTypeOf(ReconcileError{}))
				}
				return
			}
			Expect(err).NotTo(HaveOccurred())
			if tc.M3Machine.Spec.MetaData != nil {
				Expect(tc.M3Machine.Status.MetaData).To(Equal(tc.M3Machine.Spec.MetaData))
			}
			if tc.M3Machine.Spec.NetworkData != nil {
				Expect(tc.M3Machine.Status.NetworkData).To(Equal(tc.M3Machine.Spec.NetworkData))
			}
			if tc.expectClaim {
				dataTemplate := infrav1.Metal3DataClaim{}
				err = fakeCleint.Get(context.TODO(),
					client.ObjectKey{
						Name:      tc.M3Machine.Name,
						Namespace: tc.M3Machine.Namespace,
					},
					&dataTemplate,
				)
				Expect(err).NotTo(HaveOccurred())
			}
		},
		Entry("Should return nil if No Spec available", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", nil, nil, nil),
		}),
		Entry("MetaData and NetworkData should be set in spec", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", &infrav1.Metal3MachineSpec{
				MetaData:    &corev1.SecretReference{Name: "abcd"},
				NetworkData: &corev1.SecretReference{Name: "defg"},
			}, nil, nil),
		}),
		Entry("RenderedData should be set in status", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", nil, &infrav1.Metal3MachineStatus{
				RenderedData: &infrav1.Metal3ObjectRef{Name: "abcd"},
			}, nil),
		}),
		Entry("Should expect DataClaim if it does not exist yet", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", &infrav1.Metal3MachineSpec{
				DataTemplate: &infrav1.Metal3ObjectRef{Name: "abcd"},
			}, nil, nil),
			Machine:     newMachine(machineName, nil),
			expectClaim: true,
		}),
		Entry("Should not be an error if DataClaim exists", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", &infrav1.Metal3MachineSpec{
				DataTemplate: &infrav1.Metal3ObjectRef{Name: "abcd"},
			}, nil, nil),
			Machine: newMachine(machineName, nil),
			DataClaim: &infrav1.Metal3DataClaim{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "myName",
					Namespace: namespaceName,
					OwnerReferences: []metav1.OwnerReference{
						{
							Name:       "myName",
							Kind:       metal3MachineKind,
							APIVersion: infrav1.GroupVersion.String(),
						},
					},
				},
			},
			expectClaim: true,
		}),
		Entry("Should not be an error if DataClaim is empty", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", &infrav1.Metal3MachineSpec{
				DataTemplate: &infrav1.Metal3ObjectRef{Name: "abcd"},
			}, nil, nil),
			Machine:     newMachine(machineName, nil),
			DataClaim:   &infrav1.Metal3DataClaim{},
			expectClaim: true,
		}),
		Entry("Should expect claim if DataClaim ready", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", &infrav1.Metal3MachineSpec{
				DataTemplate: &infrav1.Metal3ObjectRef{Name: "abcd"},
			}, nil, nil),
			Machine: newMachine(machineName, nil),
			DataClaim: &infrav1.Metal3DataClaim{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "myName",
					Namespace: namespaceName,
					OwnerReferences: []metav1.OwnerReference{
						{
							Name:       "myName",
							Kind:       metal3MachineKind,
							APIVersion: infrav1.GroupVersion.String(),
						},
					},
				},
				Status: infrav1.Metal3DataClaimStatus{
					RenderedData: &infrav1.Metal3ObjectRef{
						Name:      "abc",
						Namespace: namespaceName,
					},
				},
			},
			expectClaim: true,
		}),
		Entry("MetaData has explicit alternate namespace", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", &infrav1.Metal3MachineSpec{
				MetaData: &corev1.SecretReference{Name: "secret", Namespace: "other-ns"},
			}, nil, nil),
			ExpectError: true,
		}),
		Entry("NetworkData has explicit alternate namespace", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", &infrav1.Metal3MachineSpec{
				NetworkData: &corev1.SecretReference{Name: "secret", Namespace: "other-ns"},
			}, nil, nil),
			ExpectError: true,
		}),
	)

	DescribeTable("Test WaitForM3MetaData",
		func(tc testCaseM3MetaData) {
			objects := []client.Object{}
			if tc.DataClaim != nil {
				objects = append(objects, tc.DataClaim)
			}
			if tc.Data != nil {
				objects = append(objects, tc.Data)
			}
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(objects...).Build()
			machineMgr, err := NewMachineManager(fakeClient, nil, nil, tc.Machine, tc.M3Machine,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			err = machineMgr.WaitForM3Metadata(context.TODO())
			if tc.ExpectError || tc.ExpectRequeue {
				Expect(err).To(HaveOccurred())
				if tc.ExpectRequeue {
					Expect(err).To(BeAssignableToTypeOf(ReconcileError{}))
				} else {
					Expect(err).NotTo(BeAssignableToTypeOf(ReconcileError{}))
				}
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
			if tc.ExpectDataStatus {
				Expect(tc.M3Machine.Status.RenderedData).To(Equal(&infrav1.Metal3ObjectRef{
					Name:      "abcd-0",
					Namespace: namespaceName,
				}))
			} else {
				Expect(tc.M3Machine.Status.RenderedData).To(BeNil())
			}
			metal3DataReadyCondition := filterCondition(tc.M3Machine.Status.Conditions, infrav1.Metal3DataReadyCondition)
			if tc.ExpectMetal3DataReadyCondition {
				Expect(metal3DataReadyCondition).To(HaveLen(1))
				if tc.ExpectMetal3DataReadyConditionStatus {
					Expect(metal3DataReadyCondition[0].Status).To(Equal(metav1.ConditionTrue))
				} else {
					Expect(metal3DataReadyCondition[0].Status).To(Equal(metav1.ConditionFalse))
				}
			} else {
				Expect(metal3DataReadyCondition).To(BeEmpty())
			}
			if tc.ExpectSecretStatus {
				if tc.Data.Spec.MetaData != nil {
					Expect(tc.M3Machine.Status.MetaData).To(Equal(&corev1.SecretReference{
						Name:      tc.Data.Spec.MetaData.Name,
						Namespace: tc.Data.Namespace,
					}))
				} else {
					Expect(tc.M3Machine.Status.MetaData).To(BeNil())
				}
				if tc.Data.Spec.NetworkData != nil {
					Expect(tc.M3Machine.Status.NetworkData).To(Equal(&corev1.SecretReference{
						Name:      tc.Data.Spec.NetworkData.Name,
						Namespace: tc.Data.Namespace,
					}))
				} else {
					Expect(tc.M3Machine.Status.NetworkData).To(BeNil())
				}
			} else {
				Expect(tc.M3Machine.Status.MetaData).To(BeNil())
				Expect(tc.M3Machine.Status.NetworkData).To(BeNil())
			}
		},
		Entry("Should return nil if Data Spec is empty", testCaseM3MetaData{
			M3Machine:                      newMetal3Machine("myName", nil, nil, nil),
			Machine:                        nil,
			ExpectMetal3DataReadyCondition: false,
		}),
		Entry("Should requeue if there is no Data template", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", &infrav1.Metal3MachineSpec{
				DataTemplate: &infrav1.Metal3ObjectRef{Name: "abcd"},
			}, nil, nil),
			Machine:                        newMachine(machineName, nil),
			ExpectRequeue:                  true,
			ExpectMetal3DataReadyCondition: false,
		}),
		Entry("Should requeue if Data claim without status", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", &infrav1.Metal3MachineSpec{
				DataTemplate: &infrav1.Metal3ObjectRef{Name: "abcd"},
			}, nil, nil),
			Machine: newMachine(machineName, nil),
			DataClaim: &infrav1.Metal3DataClaim{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "myName",
					Namespace: namespaceName,
				},
			},
			ExpectRequeue: true,
		}),
		Entry("Should requeue if Data claim with empty status", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", &infrav1.Metal3MachineSpec{
				DataTemplate: &infrav1.Metal3ObjectRef{Name: "abcd"},
			}, nil, nil),
			Machine: newMachine(machineName, nil),
			DataClaim: &infrav1.Metal3DataClaim{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "myName",
					Namespace: namespaceName,
				},
				Status: infrav1.Metal3DataClaimStatus{
					RenderedData: &infrav1.Metal3ObjectRef{},
				},
			},
			ExpectRequeue: true,
		}),
		Entry("Should requeue if Data does not exist", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", &infrav1.Metal3MachineSpec{
				DataTemplate: &infrav1.Metal3ObjectRef{Name: "abcd"},
			}, nil, nil),
			Machine: newMachine(machineName, nil),
			DataClaim: &infrav1.Metal3DataClaim{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "myName",
					Namespace: namespaceName,
				},
				Spec: infrav1.Metal3DataClaimSpec{
					Template: &infrav1.Metal3ObjectRef{
						Name:      "abcd",
						Namespace: namespaceName,
					},
				},
				Status: infrav1.Metal3DataClaimStatus{
					RenderedData: &infrav1.Metal3ObjectRef{
						Name:      "abcd-0",
						Namespace: namespaceName,
					},
				},
			},
			ExpectRequeue:    true,
			ExpectDataStatus: true,
		}),
		Entry("Should requeue if M3M status set but Data does not exist", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", nil, &infrav1.Metal3MachineStatus{
				RenderedData: &infrav1.Metal3ObjectRef{Name: "abcd-0", Namespace: namespaceName},
			}, nil),
			Machine:          newMachine(machineName, nil),
			ExpectRequeue:    true,
			ExpectDataStatus: true,
		}),
		Entry("Should requeue if Data is not ready", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", nil, &infrav1.Metal3MachineStatus{
				RenderedData: &infrav1.Metal3ObjectRef{Name: "abcd-0", Namespace: namespaceName},
			}, nil),
			Machine: newMachine(machineName, nil),
			Data: &infrav1.Metal3Data{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "abcd-0",
					Namespace: namespaceName,
				},
			},
			ExpectRequeue:                        true,
			ExpectDataStatus:                     true,
			ExpectMetal3DataReadyCondition:       true,
			ExpectMetal3DataReadyConditionStatus: false,
		}),
		Entry("Should not error if Data is ready but no secrets", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", nil, &infrav1.Metal3MachineStatus{
				RenderedData: &infrav1.Metal3ObjectRef{Name: "abcd-0", Namespace: namespaceName},
			}, nil),
			Machine: newMachine(machineName, nil),
			Data: &infrav1.Metal3Data{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "abcd-0",
					Namespace: namespaceName,
				},
				Status: infrav1.Metal3DataStatus{
					Ready: ptr.To(true),
				},
			},
			ExpectDataStatus:                     true,
			ExpectSecretStatus:                   true,
			ExpectMetal3DataReadyCondition:       true,
			ExpectMetal3DataReadyConditionStatus: true,
		}),
		Entry("Should not error if Data is ready with secrets", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", nil, &infrav1.Metal3MachineStatus{
				RenderedData: &infrav1.Metal3ObjectRef{Name: "abcd-0", Namespace: namespaceName},
			}, nil),
			Machine: newMachine(machineName, nil),
			Data: &infrav1.Metal3Data{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "abcd-0",
					Namespace: namespaceName,
				},
				Spec: infrav1.Metal3DataSpec{
					MetaData: &corev1.SecretReference{
						Name: "metadata",
					},
					NetworkData: &corev1.SecretReference{
						Name: "networkdata",
					},
				},
				Status: infrav1.Metal3DataStatus{
					Ready: ptr.To(true),
				},
			},
			ExpectDataStatus:                     true,
			ExpectSecretStatus:                   true,
			ExpectMetal3DataReadyCondition:       true,
			ExpectMetal3DataReadyConditionStatus: true,
		}),
	)

	DescribeTable("Test DissociateM3MetaData",
		func(tc testCaseM3MetaData) {
			objects := []client.Object{}
			if tc.DataClaim != nil {
				objects = append(objects, tc.DataClaim)
			}
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(objects...).Build()
			machineMgr, err := NewMachineManager(fakeClient, nil, nil, tc.Machine, tc.M3Machine,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			err = machineMgr.DissociateM3Metadata(context.TODO())
			if tc.ExpectError || tc.ExpectRequeue {
				Expect(err).To(HaveOccurred())
				if tc.ExpectRequeue {
					Expect(err).To(BeAssignableToTypeOf(ReconcileError{}))
				} else {
					Expect(err).NotTo(BeAssignableToTypeOf(ReconcileError{}))
				}
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
			Expect(tc.M3Machine.Status.RenderedData).To(BeNil())
			if tc.ExpectSecretStatus {
				Expect(tc.M3Machine.Status.MetaData).NotTo(BeNil())
				Expect(tc.M3Machine.Status.NetworkData).NotTo(BeNil())
			} else {
				Expect(tc.M3Machine.Status.MetaData).To(BeNil())
				Expect(tc.M3Machine.Status.NetworkData).To(BeNil())
			}

			if tc.DataClaim == nil {
				return
			}
			dataTemplate := infrav1.Metal3DataClaim{}
			err = fakeClient.Get(context.TODO(),
				client.ObjectKey{
					Name:      tc.M3Machine.Name,
					Namespace: tc.M3Machine.Namespace,
				},
				&dataTemplate,
			)
			Expect(err).To(HaveOccurred())
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		},
		Entry("Should return nil if No Spec", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", nil, &infrav1.Metal3MachineStatus{
				MetaData:    &corev1.SecretReference{Name: "abcd"},
				NetworkData: &corev1.SecretReference{Name: "defg"},
			}, nil),
			Machine: newMachine(machineName, nil),
		}),
		Entry("MetaData and NetworkData should be set in spec and status", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", &infrav1.Metal3MachineSpec{
				MetaData:    &corev1.SecretReference{Name: "abcd"},
				NetworkData: &corev1.SecretReference{Name: "defg"},
			}, &infrav1.Metal3MachineStatus{
				MetaData:    &corev1.SecretReference{Name: "abcd"},
				NetworkData: &corev1.SecretReference{Name: "defg"},
			}, nil),
			Machine:            newMachine(machineName, nil),
			ExpectSecretStatus: true,
		}),
		Entry("Should return nil if DataClaim not found", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", &infrav1.Metal3MachineSpec{
				DataTemplate: &infrav1.Metal3ObjectRef{
					Name:      "abc",
					Namespace: namespaceName,
				},
			}, nil, nil),
			Machine: newMachine(machineName, nil),
		}),
		Entry("Should not error if DataClaim found", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", &infrav1.Metal3MachineSpec{
				DataTemplate: &infrav1.Metal3ObjectRef{
					Name:      "abcd",
					Namespace: namespaceName,
				},
			}, nil, nil),
			Machine: newMachine(machineName, nil),
			DataClaim: &infrav1.Metal3DataClaim{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "myName",
					Namespace: namespaceName,
				},
			},
		}),
		Entry("Should return nil if DataClaim is empty", testCaseM3MetaData{
			M3Machine: newMetal3Machine("myName", &infrav1.Metal3MachineSpec{
				DataTemplate: &infrav1.Metal3ObjectRef{
					Name:      "abc",
					Namespace: namespaceName,
				},
			}, nil, nil),
			Machine:   newMachine(machineName, nil),
			DataClaim: &infrav1.Metal3DataClaim{},
		}),
	)

	type testCaseNodeReuseLabelMatches struct {
		Machine                  *clusterv1.Machine
		Host                     *bmov1alpha1.BareMetalHost
		expectNodeReuseLabelName string
		expectNodeReuseLabel     bool
		expectMatch              bool
	}
	DescribeTable("Test NodeReuseLabelMatches",
		func(tc testCaseNodeReuseLabelMatches) {
			objects := []client.Object{}
			if tc.Machine != nil {
				objects = append(objects, tc.Machine)
			}
			if tc.Host != nil {
				objects = append(objects, tc.Host)
			}
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(objects...).Build()

			machineMgr, err := NewMachineManager(fakeClient, nil, nil, tc.Machine,
				nil, logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			check := machineMgr.nodeReuseLabelMatches(context.TODO(), tc.Host)
			if tc.expectNodeReuseLabel {
				Expect(tc.Host.Labels[nodeReuseLabelName]).To(Equal(tc.expectNodeReuseLabelName))
			}
			if tc.expectMatch {
				Expect(check).To(BeTrue())
			} else {
				Expect(check).To(BeFalse())
			}
		},
		Entry("Should return false if host is nil", testCaseNodeReuseLabelMatches{
			Host:        nil,
			expectMatch: false,
		}),
		Entry("Should return false if host labels is nil", testCaseNodeReuseLabelMatches{
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Labels: nil,
				},
			},
			expectMatch: false,
		}),
		Entry("Should match, if machine is controlplane  and nodeReuseLabelName matches KubeadmControlPlane name on the host", testCaseNodeReuseLabelMatches{
			Machine: &clusterv1.Machine{
				TypeMeta: metav1.TypeMeta{},
				ObjectMeta: metav1.ObjectMeta{
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: controlplanev1.GroupVersion.String(),
							Kind:       "KubeadmControlPlane",
							Name:       "test1",
						},
					},
					Labels: map[string]string{
						clusterv1.MachineControlPlaneLabel: "cluster.x-k8s.io/control-plane",
					},
				},
			},
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Name: "cp-test1",
					Labels: map[string]string{
						nodeReuseLabelName: "cp-test1",
						"foo":              "bar",
					},
				},
			},
			expectNodeReuseLabel:     true,
			expectNodeReuseLabelName: "cp-test1",
			expectMatch:              true,
		}),
		Entry("Should return false if nodeReuseLabelName is empty for host", testCaseNodeReuseLabelMatches{
			Machine: &clusterv1.Machine{
				TypeMeta: metav1.TypeMeta{},
				ObjectMeta: metav1.ObjectMeta{
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: controlplanev1.GroupVersion.String(),
							Kind:       "KubeadmControlPlane",
							Name:       "test1",
						},
					},
					Labels: map[string]string{
						clusterv1.MachineControlPlaneLabel: "cluster.x-k8s.io/control-plane",
					},
				},
			},
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Name: "cp-test1",
					Labels: map[string]string{
						nodeReuseLabelName: "",
					},
				},
			},
			expectNodeReuseLabel: false,
			expectMatch:          false,
		}),
		Entry("Should return false if nodeReuseLabelName on the host does not match with KubeadmControlPlane name", testCaseNodeReuseLabelMatches{
			Machine: &clusterv1.Machine{
				TypeMeta: metav1.TypeMeta{},
				ObjectMeta: metav1.ObjectMeta{
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: controlplanev1.GroupVersion.String(),
							Kind:       "KubeadmControlPlane",
							Name:       "test1",
						},
					},
					Labels: map[string]string{
						clusterv1.MachineControlPlaneLabel: "cluster.x-k8s.io/control-plane",
					},
				},
			},
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Name: "cp-test1",
					Labels: map[string]string{
						nodeReuseLabelName: "abc",
					},
				},
			},
			expectNodeReuseLabel: false,
			expectMatch:          false,
		}),
		Entry("Should return false if nodeReuseLabelName on host is empty and machine is not owned by KubeadmControlPlane", testCaseNodeReuseLabelMatches{
			Machine: &clusterv1.Machine{
				TypeMeta: metav1.TypeMeta{},
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						clusterv1.MachineControlPlaneLabel: "",
					},
				},
			},
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Name: "md-test1",
					Labels: map[string]string{
						nodeReuseLabelName: "",
					},
				},
			},
			expectNodeReuseLabel: false,
			expectMatch:          false,
		}),
		Entry("Should return false if nodeReuseLabelName on the host does not match with MachineDeployment name", testCaseNodeReuseLabelMatches{
			Machine: &clusterv1.Machine{
				TypeMeta: metav1.TypeMeta{},
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						clusterv1.MachineDeploymentNameLabel: "cluster.x-k8s.io/deployment-name",
					},
				},
			},
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Name: "md-test1",
					Labels: map[string]string{
						nodeReuseLabelName: "abc",
					},
				},
			},
			expectNodeReuseLabel: false,
			expectMatch:          false,
		}),
	)

	type testCaseNodeReuseLabelExists struct {
		Host                 *bmov1alpha1.BareMetalHost
		expectNodeReuseLabel bool
	}
	DescribeTable("Test NodeReuseLabelExists",
		func(tc testCaseNodeReuseLabelExists) {
			objects := []client.Object{}
			if tc.Host != nil {
				objects = append(objects, tc.Host)
			}
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(objects...).Build()

			machineMgr, err := NewMachineManager(fakeClient, nil, nil, nil,
				nil, logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			check := machineMgr.nodeReuseLabelExists(context.TODO(), tc.Host)
			Expect(err).NotTo(HaveOccurred())
			if tc.expectNodeReuseLabel {
				Expect(check).To(BeTrue())
			} else {
				Expect(check).To(BeFalse())
			}
		},
		Entry("Node reuse label exists on the host", testCaseNodeReuseLabelExists{
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						nodeReuseLabelName: cpName,
						"foo":              "bar",
					},
				},
			},
			expectNodeReuseLabel: true,
		}),
		Entry("Node reuse label does not exist on the host", testCaseNodeReuseLabelExists{
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{},
				},
			},
			expectNodeReuseLabel: false,
		}),
		Entry("Should return false if host is nil", testCaseNodeReuseLabelExists{
			Host:                 nil,
			expectNodeReuseLabel: false,
		}),
		Entry("Should return false if host Labels is nil", testCaseNodeReuseLabelExists{
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Labels: nil,
				},
			},
			expectNodeReuseLabel: false,
		}),
	)

	type testCaseGetControlPlaneName struct {
		Machine        *clusterv1.Machine
		expectedCp     bool
		expectedCpName string
		expectError    bool
	}

	DescribeTable("Test getControlPlaneName",
		func(tc testCaseGetControlPlaneName) {
			objects := []client.Object{}
			if tc.Machine != nil {
				objects = append(objects, tc.Machine)
			}
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(objects...).Build()
			machineMgr, err := NewMachineManager(fakeClient, nil, nil, tc.Machine,
				nil, logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			result, err := machineMgr.getControlPlaneName(context.TODO())
			if tc.expectError {
				Expect(err).To(HaveOccurred())
			} else {
				Expect(err).NotTo(HaveOccurred())
			}

			if tc.expectedCp {
				Expect(result).To(Equal(tc.expectedCpName))
			}

		},
		Entry("Should find the expected cp", testCaseGetControlPlaneName{
			Machine: &clusterv1.Machine{
				ObjectMeta: metav1.ObjectMeta{
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: controlplanev1.GroupVersion.String(),
							Kind:       "KubeadmControlPlane",
							Name:       "test1",
						},
					},
				},
			},
			expectError:    false,
			expectedCp:     true,
			expectedCpName: "cp-test1",
		}),
		Entry("Should find the expected ControlPlane for any Kind/Provider", testCaseGetControlPlaneName{
			Machine: &clusterv1.Machine{
				ObjectMeta: metav1.ObjectMeta{
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: controlplanev1.GroupVersion.String(),
							Kind:       "AnyControlPlane",
							Name:       "test1",
						},
					},
				},
			},
			expectError:    false,
			expectedCp:     true,
			expectedCpName: "cp-test1",
		}),
		Entry("Should not find the expected cp, API version is not correct", testCaseGetControlPlaneName{
			Machine: &clusterv1.Machine{
				ObjectMeta: metav1.ObjectMeta{
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: infrav1.GroupVersion.String(),
							Kind:       "KubeadmControlPlane",
							Name:       "test1",
						},
					},
				},
			},
			expectError: true,
		}),
		Entry("Should not find the expected cp and error when machine is nil", testCaseGetControlPlaneName{
			Machine:     nil,
			expectError: true,
		}),
		Entry("Should give an error if Machine.ObjectMeta.OwnerReferences is nil", testCaseGetControlPlaneName{
			Machine: &clusterv1.Machine{
				ObjectMeta: metav1.ObjectMeta{
					OwnerReferences: nil,
				},
			},
			expectError: true,
		}),
	)

	type testCaseGetMachineDeploymentName struct {
		Machine            *clusterv1.Machine
		MachineSetList     *clusterv1.MachineSetList
		expectedMachineSet *clusterv1.MachineSet
		expectedMD         bool
		expectedMDName     string
		expectError        bool
		failingResource    *client.ObjectKey
	}
	DescribeTable("Test GetMachineDeploymentName",
		func(tc testCaseGetMachineDeploymentName) {
			objects := []client.Object{}
			if tc.Machine != nil {
				objects = append(objects, tc.Machine)
			}
			if tc.MachineSetList != nil {
				for i := range tc.MachineSetList.Items {
					objects = append(objects, &tc.MachineSetList.DeepCopy().Items[i])
				}
			}
			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(objects...).Build()
			if tc.failingResource != nil {
				fakeClient = &FailingClient{WithWatch: fakeClient, FailingResource: *tc.failingResource}
			}
			machineMgr, err := NewMachineSetManager(fakeClient, tc.Machine,
				tc.MachineSetList, logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			result, err := machineMgr.getMachineDeploymentName(context.TODO())
			if tc.expectError {
				Expect(err).To(HaveOccurred())
				Expect(tc.expectedMachineSet).To(BeNil())
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
			if tc.expectedMD {
				Expect(result).To(Equal(tc.expectedMDName))
			} else {
				Expect(tc.expectedMDName).To(BeEmpty())
			}
		},
		Entry("Should find the expected MachineDeployment name", testCaseGetMachineDeploymentName{
			Machine: machineOwnedByMachineSet(),
			MachineSetList: &clusterv1.MachineSetList{
				TypeMeta: metav1.TypeMeta{
					APIVersion: clusterv1.GroupVersion.String(),
					Kind:       "MachineSetList",
				},
				ListMeta: metav1.ListMeta{},
				Items: []clusterv1.MachineSet{
					{
						TypeMeta: metav1.TypeMeta{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "MachineSet",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name: "ms-test1",
							OwnerReferences: []metav1.OwnerReference{
								{
									APIVersion: clusterv1.GroupVersion.String(),
									Kind:       "MachineDeployment",
									Name:       "test1",
								},
							},
						},
					},
					{
						TypeMeta: metav1.TypeMeta{},
						ObjectMeta: metav1.ObjectMeta{
							Name: "test2",
						},
					},
					{
						TypeMeta: metav1.TypeMeta{},
						ObjectMeta: metav1.ObjectMeta{
							Name: "test3",
						},
					},
				},
			},
			expectedMachineSet: &clusterv1.MachineSet{
				ObjectMeta: metav1.ObjectMeta{
					Name: "ms-test1",
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "MachineDeployment",
							Name:       "test1",
						},
					},
				},
			},
			expectError:    false,
			expectedMD:     true,
			expectedMDName: "md-test1",
		}),
		Entry("Should return an error when a transient error occurs while fetching machineSet", testCaseGetMachineDeploymentName{
			Machine: machineOwnedByMachineSet(),
			MachineSetList: &clusterv1.MachineSetList{
				TypeMeta: metav1.TypeMeta{
					APIVersion: clusterv1.GroupVersion.String(),
					Kind:       "MachineSetList",
				},
				ListMeta: metav1.ListMeta{},
				Items: []clusterv1.MachineSet{
					{
						TypeMeta: metav1.TypeMeta{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "MachineSet",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name: "ms-test1",
							OwnerReferences: []metav1.OwnerReference{
								{
									APIVersion: clusterv1.GroupVersion.String(),
									Kind:       "MachineDeployment",
									Name:       "test1",
								},
							},
						},
					},
					{
						TypeMeta: metav1.TypeMeta{},
						ObjectMeta: metav1.ObjectMeta{
							Name: "test2",
						},
					},
					{
						TypeMeta: metav1.TypeMeta{},
						ObjectMeta: metav1.ObjectMeta{
							Name: "test3",
						},
					},
				},
			},
			failingResource: &client.ObjectKey{Name: "ms-test1"},
			expectError:     true,
		}),

		Entry("Should not find the expected MachineDeployment name, MachineSet OwnerRef Kind is not correct", testCaseGetMachineDeploymentName{
			Machine: machineOwnedByMachineSet(),
			MachineSetList: &clusterv1.MachineSetList{
				TypeMeta: metav1.TypeMeta{
					APIVersion: clusterv1.GroupVersion.String(),
					Kind:       "MachineSetList",
				},
				ListMeta: metav1.ListMeta{},
				Items: []clusterv1.MachineSet{
					{
						TypeMeta: metav1.TypeMeta{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "MachineSet",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name: "ms-test1",
							OwnerReferences: []metav1.OwnerReference{
								{
									APIVersion: clusterv1.GroupVersion.String(),
									Kind:       "WrongMachineSetOwnerRefKind",
									Name:       "test1",
								},
							},
						},
					},
					{
						TypeMeta: metav1.TypeMeta{},
						ObjectMeta: metav1.ObjectMeta{
							Name: "test2",
						},
					},
				},
			},
			expectedMachineSet: nil,
			expectError:        true,
			expectedMD:         false,
			expectedMDName:     "",
		}),
		Entry("Should not find the expected MachineDeployment name, MachineSet OwnerRef APIVersion is not correct", testCaseGetMachineDeploymentName{
			Machine: machineOwnedByMachineSet(),
			MachineSetList: &clusterv1.MachineSetList{
				TypeMeta: metav1.TypeMeta{
					APIVersion: clusterv1.GroupVersion.String(),
					Kind:       "MachineSetList",
				},
				ListMeta: metav1.ListMeta{},
				Items: []clusterv1.MachineSet{
					{
						TypeMeta: metav1.TypeMeta{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "MachineSet",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name: "ms-test1",
							OwnerReferences: []metav1.OwnerReference{
								{
									APIVersion: infrav1.GroupVersion.String(),
									Kind:       "MachineDeployment",
									Name:       "test1",
								},
							},
						},
					},
					{
						TypeMeta: metav1.TypeMeta{},
						ObjectMeta: metav1.ObjectMeta{
							Name: "test2",
						},
					},
				},
			},
			expectedMachineSet: nil,
			expectError:        true,
			expectedMD:         false,
			expectedMDName:     "",
		}),
		Entry("Should not find the expected MachineDeployment name, MachineSet OwnerRef is empty", testCaseGetMachineDeploymentName{
			Machine: machineOwnedByMachineSet(),
			MachineSetList: &clusterv1.MachineSetList{
				TypeMeta: metav1.TypeMeta{
					APIVersion: clusterv1.GroupVersion.String(),
					Kind:       "MachineSetList",
				},
				ListMeta: metav1.ListMeta{},
				Items: []clusterv1.MachineSet{
					{
						TypeMeta: metav1.TypeMeta{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "MachineSet",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name:            "ms-test1",
							OwnerReferences: []metav1.OwnerReference{},
						},
					},
					{
						TypeMeta: metav1.TypeMeta{},
						ObjectMeta: metav1.ObjectMeta{
							Name: "test2",
						},
					},
				},
			},
			expectedMachineSet: nil,
			expectError:        true,
			expectedMD:         false,
			expectedMDName:     "",
		}),
	)

	type testCaseGetMachineSet struct {
		Machine            *clusterv1.Machine
		MachineSetList     *clusterv1.MachineSetList
		expectedMachineSet *clusterv1.MachineSet
		expectError        bool
	}
	DescribeTable("Test GetMachineSet",
		func(tc testCaseGetMachineSet) {
			objects := []client.Object{}
			if tc.MachineSetList != nil {
				for i := range tc.MachineSetList.Items {
					objects = append(objects, &tc.MachineSetList.DeepCopy().Items[i])
				}
			}
			if tc.Machine != nil {
				objects = append(objects, tc.Machine)
			}

			fakeClient := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(objects...).Build()
			machineMgr, err := NewMachineSetManager(fakeClient, tc.Machine,
				tc.MachineSetList,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			result, err := machineMgr.getMachineSet(context.TODO())
			if tc.expectError {
				Expect(err).To(HaveOccurred())
				Expect(tc.expectedMachineSet).To(BeNil())
			} else {
				Expect(err).NotTo(HaveOccurred())
				if tc.expectedMachineSet != nil {
					Expect(result.Name).To(Equal(tc.expectedMachineSet.Name))
				} else {
					Expect(result).To(BeNil())
				}
			}
		},
		Entry("Should find the expected Machineset", testCaseGetMachineSet{
			Machine: machineOwnedByMachineSet(),
			MachineSetList: &clusterv1.MachineSetList{
				TypeMeta: metav1.TypeMeta{
					APIVersion: clusterv1.GroupVersion.String(),
					Kind:       "MachineSetList",
				},
				ListMeta: metav1.ListMeta{},
				Items: []clusterv1.MachineSet{
					{
						TypeMeta: metav1.TypeMeta{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "MachineSet",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name: "ms-test1",
						},
					},
					{
						TypeMeta: metav1.TypeMeta{},
						ObjectMeta: metav1.ObjectMeta{
							Name: "test2",
						},
					},
					{
						TypeMeta: metav1.TypeMeta{},
						ObjectMeta: metav1.ObjectMeta{
							Name: "test3",
						},
					},
				},
			},
			expectedMachineSet: &clusterv1.MachineSet{
				TypeMeta:   metav1.TypeMeta{},
				ObjectMeta: testObjectMeta("ms-test1", "", ""),
			},
		}),
		Entry("Should not find the Machineset when machine is nil", testCaseGetMachineSet{
			Machine:            nil,
			expectedMachineSet: nil,
			MachineSetList:     nil,
			expectError:        false,
		}),
		Entry("Should not find the Machineset when machine is a controlplane", testCaseGetMachineSet{
			Machine: &clusterv1.Machine{
				TypeMeta: metav1.TypeMeta{},
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						clusterv1.MachineControlPlaneLabel: "cluster.x-k8s.io/control-plane",
					},
				},
			},
			expectedMachineSet: nil,
			MachineSetList:     nil,
			expectError:        false,
		}),
		Entry("Should not find the Machineset when machine ownerRef is empty", testCaseGetMachineSet{
			Machine: &clusterv1.Machine{
				TypeMeta: metav1.TypeMeta{},
				ObjectMeta: metav1.ObjectMeta{
					OwnerReferences: []metav1.OwnerReference{},
				},
			},
			expectedMachineSet: nil,
			MachineSetList:     nil,
			expectError:        false,
		}),
		Entry("Should not find the Machineset when machine ownerRef Kind is not correct", testCaseGetMachineSet{
			Machine: &clusterv1.Machine{
				TypeMeta: metav1.TypeMeta{},
				ObjectMeta: metav1.ObjectMeta{
					OwnerReferences: []metav1.OwnerReference{
						{
							Kind: "TestMachine",
						},
					},
				},
			},
			MachineSetList: &clusterv1.MachineSetList{
				TypeMeta: metav1.TypeMeta{
					APIVersion: clusterv1.GroupVersion.String(),
					Kind:       "MachineSetList",
				},
				ListMeta: metav1.ListMeta{},
				Items: []clusterv1.MachineSet{
					{
						TypeMeta: metav1.TypeMeta{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "MachineSet",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name: "ms-test1",
						},
					},
					{
						TypeMeta: metav1.TypeMeta{},
						ObjectMeta: metav1.ObjectMeta{
							Name: "test2",
						},
					},
				},
			},
			expectedMachineSet: nil,
			expectError:        false,
		}),
		Entry("Should not find the Machineset when machine ownerRef APIVersion is not correct", testCaseGetMachineSet{
			Machine: &clusterv1.Machine{
				TypeMeta: metav1.TypeMeta{},
				ObjectMeta: metav1.ObjectMeta{
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: infrav1.GroupVersion.String(),
						},
					},
				},
			},
			MachineSetList: &clusterv1.MachineSetList{
				TypeMeta: metav1.TypeMeta{
					APIVersion: clusterv1.GroupVersion.String(),
					Kind:       "MachineSetList",
				},
				ListMeta: metav1.ListMeta{},
				Items: []clusterv1.MachineSet{
					{
						TypeMeta: metav1.TypeMeta{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "MachineSet",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name: "ms-test1",
						},
					},
					{
						TypeMeta: metav1.TypeMeta{},
						ObjectMeta: metav1.ObjectMeta{
							Name: "test2",
						},
					},
				},
			},
			expectedMachineSet: nil,
			expectError:        false,
		}),
		Entry("Should not find the Machineset when UID is not correct", testCaseGetMachineSet{
			Machine: &clusterv1.Machine{
				TypeMeta: metav1.TypeMeta{},
				ObjectMeta: metav1.ObjectMeta{
					OwnerReferences: []metav1.OwnerReference{
						{
							UID: "foo",
						},
					},
				},
			},
			MachineSetList: &clusterv1.MachineSetList{
				TypeMeta: metav1.TypeMeta{
					APIVersion: clusterv1.GroupVersion.String(),
					Kind:       "MachineSetList",
				},
				ListMeta: metav1.ListMeta{},
				Items: []clusterv1.MachineSet{
					{
						TypeMeta: metav1.TypeMeta{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "MachineSet",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name: "ms-test1",
							UID:  "foo1",
						},
					},
					{
						TypeMeta: metav1.TypeMeta{},
						ObjectMeta: metav1.ObjectMeta{
							Name: "test2",
							UID:  "foo2",
						},
					},
				},
			},
			expectedMachineSet: nil,
			expectError:        false,
		}),
	)

	type testCaseDuplicateProviderIDsExist struct {
		Machine     *clusterv1.Machine
		validNodes  map[string][]corev1.Node
		providerID  string
		expectError bool
	}

	DescribeTable("Test duplicateProviderIDsExist",
		func(tc testCaseDuplicateProviderIDsExist) {
			machineMgr, err := NewMachineManager(nil, nil, nil, tc.Machine,
				nil, logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			err = machineMgr.duplicateProviderIDsExist(tc.validNodes, tc.providerID)
			if tc.expectError {
				Expect(err).To(HaveOccurred())
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
		},

		Entry("Should find duplicates if validNodes node count is more than 1 for a providerID", testCaseDuplicateProviderIDsExist{
			validNodes: map[string][]corev1.Node{
				"metal3://metal3/node-0/test-controlplane-xyz": {corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "test1"}}, corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "test2"}}},
			},
			providerID:  "",
			expectError: true,
		}),
		Entry("Should not find duplicates if providerID is in use by single node", testCaseDuplicateProviderIDsExist{
			validNodes: map[string][]corev1.Node{
				"metal3://metal3/node-0/test-controlplane-xyz": {corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "test1"}}},
			},
			providerID:  "metal3://metal3/node-0/test-controlplane-xyz",
			expectError: false,
		}),
		Entry("Should not find duplicates if validNodes is nil", testCaseDuplicateProviderIDsExist{
			validNodes:  nil,
			providerID:  "metal3://metal3/node-0/test-controlplane-xyz",
			expectError: false,
		}),
		Entry("Should find duplicates if providerID's common prefix metal3://<namespace>/<bmh>/ is a substring of multiple validNodes providerIDs", testCaseDuplicateProviderIDsExist{
			validNodes: map[string][]corev1.Node{
				"metal3://metal3/node-0/test-controlplane-xyz": {corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "test1"}}},
				"metal3://metal3/node-0/test-controlplane-123": {corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "test2"}}},
			},
			providerID:  "metal3://metal3/node-0/test-controlplane-000",
			expectError: true,
		}),
		Entry("Should find duplicates if there are overlapping names of validNodes providerID in the 'new' format without common prefix", testCaseDuplicateProviderIDsExist{
			validNodes: map[string][]corev1.Node{
				"metal3://worker-1":  {corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "test1"}}},
				"metal3://worker-10": {corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "test2"}}},
			},
			providerID:  "metal3://worker-1",
			expectError: true,
		}),
		Entry("Should not find duplicates when providerIDNew is empty and validNodes length is 1", testCaseDuplicateProviderIDsExist{
			validNodes: map[string][]corev1.Node{
				"metal3://metal3/node-0/test-controlplane-xyz": {corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "test1"}}},
			},
			providerID:  "",
			expectError: false,
		}),
		Entry("Should not find duplicates if validNodes contains a single node with a completely different providerID", testCaseDuplicateProviderIDsExist{
			validNodes: map[string][]corev1.Node{
				"metal3://metal3/other-bmh/other-m3m": {corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "test1"}}},
			},
			providerID:  "metal3://metal3/node-0/test-controlplane-000",
			expectError: false,
		}),
		Entry("Should not find duplicates if validNodes contains multiple nodes but only one shares the same BMH prefix", testCaseDuplicateProviderIDsExist{
			validNodes: map[string][]corev1.Node{
				"metal3://metal3/node-0/test-controlplane-xyz": {corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "test1"}}},
				"metal3://metal3/other-bmh/other-m3m":          {corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "test2"}}},
			},
			providerID:  "metal3://metal3/node-0/test-controlplane-000",
			expectError: false,
		}),
	)

	// getMetal3MachineTemplate must never read a Metal3MachineTemplate from a
	// namespace other than the Machine's own, even when the control plane object
	// asks it to via spec.machineTemplate.spec.infrastructureRef.namespace.
	//
	// The control plane object has to be seeded as unstructured under a GVK that
	// is not registered as a typed Go type: the typed
	// KubeadmControlPlaneMachineTemplateSpec.InfrastructureRef is a
	// ContractVersionedObjectReference and has no namespace field at all, so a
	// typed object (or an unstructured one whose GVK maps to a typed struct)
	// would silently drop the namespace and the test would pass vacuously.
	type testCaseControlPlaneTemplateNamespace struct {
		refNamespace              string
		templateInMachineNS       bool
		templateInForeignNS       bool
		expectTemplate            bool
		expectedTemplateNamespace string
		expectedNodeReuse         bool
	}

	const (
		foreignNamespace    = "attacker-ns"
		sharedTemplateName  = "shared-template-name"
		fakeControlPlaneAPI = "controlplane.cluster.x-k8s.io/v1beta2"
		fakeControlPlaneKnd = "FooControlPlane"
		fakeControlPlaneNom = "foo-control-plane"
	)

	DescribeTable("Test getMetal3MachineTemplate control plane namespace clamping",
		func(tc testCaseControlPlaneTemplateNamespace) {
			machine := &clusterv1.Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:      machineName,
					Namespace: namespaceName,
					Labels: map[string]string{
						clusterv1.MachineControlPlaneLabel: "",
					},
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: fakeControlPlaneAPI,
							Kind:       fakeControlPlaneKnd,
							Name:       fakeControlPlaneNom,
						},
					},
				},
			}

			infraRef := map[string]interface{}{
				"name": sharedTemplateName,
			}
			if tc.refNamespace != "" {
				infraRef["namespace"] = tc.refNamespace
			}
			cpObj := &unstructured.Unstructured{
				Object: map[string]interface{}{
					"apiVersion": fakeControlPlaneAPI,
					"kind":       fakeControlPlaneKnd,
					"metadata": map[string]interface{}{
						"name":      fakeControlPlaneNom,
						"namespace": namespaceName,
					},
					"spec": map[string]interface{}{
						"machineTemplate": map[string]interface{}{
							"spec": map[string]interface{}{
								"infrastructureRef": infraRef,
							},
						},
					},
				},
			}

			objects := []client.Object{cpObj}
			// Both templates share a name and differ only by namespace and by
			// NodeReuse, so the assertions can tell which one was fetched.
			if tc.templateInMachineNS {
				objects = append(objects, newM3MachineTemplateWithNodeReuse(sharedTemplateName, namespaceName, true))
			}
			if tc.templateInForeignNS {
				objects = append(objects, newM3MachineTemplateWithNodeReuse(sharedTemplateName, foreignNamespace, false))
			}

			scheme := setupSchemeMm()
			cpGVK := schema.FromAPIVersionAndKind(fakeControlPlaneAPI, fakeControlPlaneKnd)
			scheme.AddKnownTypeWithName(cpGVK, &unstructured.Unstructured{})
			scheme.AddKnownTypeWithName(cpGVK.GroupVersion().WithKind(fakeControlPlaneKnd+"List"), &unstructured.UnstructuredList{})

			fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
			machineMgr, err := NewMachineManager(fakeClient, nil, nil, machine,
				newMetal3Machine(metal3machineName, nil, nil, nil), logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			m3mt, err := machineMgr.getMetal3MachineTemplate(context.TODO())
			Expect(err).NotTo(HaveOccurred())

			if !tc.expectTemplate {
				Expect(m3mt).To(BeNil())
				return
			}
			Expect(m3mt).NotTo(BeNil())
			Expect(m3mt.Namespace).To(Equal(tc.expectedTemplateNamespace))
			Expect(ptr.Deref(m3mt.Spec.NodeReuse, false)).To(Equal(tc.expectedNodeReuse))
		},
		Entry("Foreign ref namespace is ignored when a template exists in the Machine namespace", testCaseControlPlaneTemplateNamespace{
			refNamespace:              foreignNamespace,
			templateInMachineNS:       true,
			templateInForeignNS:       true,
			expectTemplate:            true,
			expectedTemplateNamespace: namespaceName,
			expectedNodeReuse:         true,
		}),
		Entry("Foreign ref namespace is never read when only the foreign template exists", testCaseControlPlaneTemplateNamespace{
			refNamespace:        foreignNamespace,
			templateInMachineNS: false,
			templateInForeignNS: true,
			expectTemplate:      false,
		}),
	)
})

/*-----------------------------------
---------Helper functions------------
------------------------------------*/

// newM3MachineTemplateWithNodeReuse builds a Metal3MachineTemplate whose only
// distinguishing payload is NodeReuse, so tests can tell two templates sharing a
// name in different namespaces apart.
func newM3MachineTemplateWithNodeReuse(name, namespace string, nodeReuse bool) *infrav1.Metal3MachineTemplate {
	return &infrav1.Metal3MachineTemplate{
		TypeMeta: metav1.TypeMeta{
			APIVersion: infrav1.GroupVersion.String(),
			Kind:       "Metal3MachineTemplate",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
		Spec: infrav1.Metal3MachineTemplateSpec{
			NodeReuse: ptr.To(nodeReuse),
		},
	}
}

func setupSchemeMm() *runtime.Scheme {
	s := runtime.NewScheme()
	if err := infrav1.AddToScheme(s); err != nil {
		panic(err)
	}
	if err := bmov1alpha1.AddToScheme(s); err != nil {
		panic(err)
	}
	if err := corev1.AddToScheme(s); err != nil {
		panic(err)
	}
	if err := clusterv1.AddToScheme(s); err != nil {
		panic(err)
	}
	if err := clusterv1.AddToScheme(s); err != nil {
		panic(err)
	}
	return s
}

func newConfig(userDataNamespace string,
	labels map[string]string, reqs []infrav1.HostSelectorRequirement, failureDomain string,
) (*infrav1.Metal3Machine, *clusterv1.ContractVersionedObjectReference) {
	config := infrav1.Metal3Machine{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespaceName,
		},
		Spec: infrav1.Metal3MachineSpec{
			Image: infrav1.Image{
				URL:        testImageURL,
				Checksum:   ptr.To(testImageChecksumURL),
				DiskFormat: testImageDiskFormat,
			},
			UserData: &corev1.SecretReference{
				Name:      testUserDataSecretName,
				Namespace: userDataNamespace,
			},
			HostSelector: &infrav1.HostSelector{
				MatchLabels:      labels,
				MatchExpressions: reqs,
			},
			FailureDomain: failureDomain,
		},
		Status: infrav1.Metal3MachineStatus{
			UserData: &corev1.SecretReference{
				Name:      testUserDataSecretName,
				Namespace: userDataNamespace,
			},
			MetaData: &corev1.SecretReference{
				Name:      testMetaDataSecretName,
				Namespace: userDataNamespace,
			},
			NetworkData: &corev1.SecretReference{
				Name:      testNetworkDataSecretName,
				Namespace: userDataNamespace,
			},
		},
	}

	infrastructureRef := &clusterv1.ContractVersionedObjectReference{
		Name:     "someothermachine",
		Kind:     metal3MachineKind,
		APIGroup: infrav1.GroupVersion.Group,
	}
	return &config, infrastructureRef
}

func newMachine(machineName string, infraRef *clusterv1.ContractVersionedObjectReference,
) *clusterv1.Machine {
	if machineName == "" {
		return &clusterv1.Machine{}
	}

	if infraRef == nil {
		infraRef = &clusterv1.ContractVersionedObjectReference{}
	}

	machine := &clusterv1.Machine{
		TypeMeta: metav1.TypeMeta{
			Kind:       "Machine",
			APIVersion: clusterv1.GroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      machineName,
			Namespace: namespaceName,
		},
		Spec: clusterv1.MachineSpec{
			ClusterName:       clusterName,
			InfrastructureRef: *infraRef,
			Bootstrap: clusterv1.Bootstrap{
				ConfigRef:      clusterv1.ContractVersionedObjectReference{},
				DataSecretName: nil,
			},
		},
	}
	return machine
}

func newMetal3Machine(name string,
	spec *infrav1.Metal3MachineSpec,
	status *infrav1.Metal3MachineStatus,
	objMeta *metav1.ObjectMeta) *infrav1.Metal3Machine {
	if name == "" {
		return &infrav1.Metal3Machine{}
	}
	if objMeta == nil {
		objMeta = &metav1.ObjectMeta{
			Name:      name,
			Namespace: namespaceName,
		}
	}

	typeMeta := &metav1.TypeMeta{
		Kind:       metal3MachineKind,
		APIVersion: infrav1.GroupVersion.String(),
	}

	if spec == nil {
		spec = &infrav1.Metal3MachineSpec{}
	}
	if status == nil {
		status = &infrav1.Metal3MachineStatus{}
	}

	return &infrav1.Metal3Machine{
		TypeMeta:   *typeMeta,
		ObjectMeta: *objMeta,
		Spec:       *spec,
		Status:     *status,
	}
}

func newBareMetalHost(name string,
	spec *bmov1alpha1.BareMetalHostSpec,
	state bmov1alpha1.ProvisioningState,
	status *bmov1alpha1.BareMetalHostStatus,
	powerOn bool,
	autoCleanMode string,
	clusterlabel bool,
	bmhUID string,
	disablePowerOff bool) *bmov1alpha1.BareMetalHost {
	if name == "" {
		return &bmov1alpha1.BareMetalHost{
			ObjectMeta: testObjectMeta("", namespaceName, ""),
		}
	}

	uid := defaultBMHUID
	if bmhUID != "" {
		uid = types.UID(bmhUID)
	}

	objMeta := &metav1.ObjectMeta{
		Name:      name,
		Namespace: namespaceName,
		UID:       uid,
	}

	if clusterlabel == true {
		objMeta = &metav1.ObjectMeta{
			Name:      name,
			Namespace: namespaceName,
			UID:       uid,
			Labels: map[string]string{
				clusterv1.ClusterNameLabel: clusterName,
				"foo":                      "bar",
			},
		}
	}

	if spec == nil {
		return &bmov1alpha1.BareMetalHost{
			ObjectMeta: *objMeta,
		}
	}
	spec.AutomatedCleaningMode = bmov1alpha1.AutomatedCleaningMode(autoCleanMode)
	spec.DisablePowerOff = disablePowerOff

	if status != nil {
		status.Provisioning.State = state
		status.PoweredOn = powerOn
	} else {
		status = &bmov1alpha1.BareMetalHostStatus{}
	}

	return &bmov1alpha1.BareMetalHost{
		ObjectMeta: *objMeta,
		Spec:       *spec,
		Status:     *status,
	}
}

func newBMCSecret(name string, clusterlabel bool) *corev1.Secret {
	objMeta := &metav1.ObjectMeta{
		Name:      name,
		Namespace: namespaceName,
	}
	if clusterlabel == true {
		objMeta = &metav1.ObjectMeta{
			Name:      name,
			Namespace: namespaceName,
			Labels: map[string]string{
				clusterv1.ClusterNameLabel: clusterName,
				"foo":                      "bar",
			},
		}
	}
	return &corev1.Secret{
		TypeMeta: metav1.TypeMeta{
			Kind:       "Secret",
			APIVersion: "v1",
		},
		ObjectMeta: *objMeta,
		Type:       "Opaque",
	}
}

func newSecret() *corev1.Secret {
	return &corev1.Secret{
		TypeMeta: metav1.TypeMeta{
			Kind:       "Secret",
			APIVersion: "v1",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:       metal3machineName + "-user-data",
			Namespace:  namespaceName,
			Finalizers: []string{"abcd"},
		},
		Data: map[string][]byte{
			"userData": []byte("QmFyRm9vCg=="),
		},
		Type: "Opaque",
	}
}

func filterCondition(conditions []metav1.Condition, conditionType string) []metav1.Condition {
	filtered := []metav1.Condition{}
	for i := range conditions {
		if conditions[i].Type == conditionType {
			filtered = append(filtered, conditions[i])
		}
	}
	return filtered
}

type FailingClient struct {
	client.WithWatch
	FailingResource client.ObjectKey
}

var errTransient = errors.New("transient failure")

func (fc *FailingClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if key == fc.FailingResource {
		return errTransient
	}
	return fc.WithWatch.Get(ctx, key, obj, opts...)
}
