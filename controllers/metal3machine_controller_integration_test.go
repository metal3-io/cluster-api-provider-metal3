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

package controllers

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/go-logr/logr"
	bmov1alpha1 "github.com/metal3-io/baremetal-operator/apis/metal3.io/v1alpha1"
	infrav1 "github.com/metal3-io/cluster-api-provider-metal3/api/v1beta2"
	"github.com/metal3-io/cluster-api-provider-metal3/baremetal"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientfake "k8s.io/client-go/kubernetes/fake"
	clientcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	capierrors "sigs.k8s.io/cluster-api/api/deprecated/errors"
	"sigs.k8s.io/cluster-api/util/conditions"
	deprecatedv1beta1conditions "sigs.k8s.io/cluster-api/util/conditions/deprecated/v1beta1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

var defaultBMHUID = types.UID("63856098-4b80-11ec-81d3-0242ac130003")

var providerID = fmt.Sprintf("%s%s/%s/%s", baremetal.ProviderIDPrefix, namespaceName, baremetalhostName, metal3machineName)

var bootstrapDataSecretName = "testdatasecret"

var v1beta1BootstrapReadyTrue = clusterv1.Conditions{clusterv1.Condition{Type: clusterv1.BootstrapReadyV1Beta1Condition, Status: corev1.ConditionTrue}}

func m3mOwnerRefs() []metav1.OwnerReference {
	return []metav1.OwnerReference{
		{
			APIVersion: clusterv1.GroupVersion.String(),
			Kind:       "Machine",
			Name:       machineName,
		},
	}
}

func m3mMetaWithOwnerRef() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:            metal3machineName,
		Namespace:       namespaceName,
		OwnerReferences: m3mOwnerRefs(),
		Annotations:     map[string]string{},
	}
}

func m3mMetaWithDeletion() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:              metal3machineName,
		Namespace:         namespaceName,
		DeletionTimestamp: &deletionTimestamp,
		Finalizers:        []string{"foo"},
		OwnerReferences:   m3mOwnerRefs(),
		Annotations:       map[string]string{},
	}
}

func m3mMetaWithAnnotation() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:            metal3machineName,
		Namespace:       namespaceName,
		OwnerReferences: m3mOwnerRefs(),
		Annotations: map[string]string{
			baremetal.HostAnnotation: namespaceName + "/" + baremetalhostName,
		},
	}
}

func m3mMetaWithIncorrectAnnotation() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:            metal3machineName,
		Namespace:       namespaceName,
		OwnerReferences: m3mOwnerRefs(),
		Annotations: map[string]string{
			baremetal.HostAnnotation: "///incorrectFormat",
		},
	}
}

func m3mMetaWithAnnotationDeletion() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:              metal3machineName,
		Namespace:         namespaceName,
		DeletionTimestamp: &deletionTimestamp,
		Finalizers:        []string{"foo"},
		OwnerReferences:   m3mOwnerRefs(),
		Annotations: map[string]string{
			baremetal.HostAnnotation: namespaceName + "/" + baremetalhostName,
		},
	}
}

func userDataSecret() *corev1.Secret {
	return &corev1.Secret{
		TypeMeta: metav1.TypeMeta{
			Kind:       "Secret",
			APIVersion: "v1",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      metal3machineName + "-user-data",
			Namespace: namespaceName,
		},

		Type: "Opaque",
	}
}

func m3mSpecWithSecret() *infrav1.Metal3MachineSpec {
	return &infrav1.Metal3MachineSpec{
		UserData: &corev1.SecretReference{
			Name:      metal3machineName + "-user-data",
			Namespace: namespaceName,
		},
	}
}

func metal3machineWithOwnerRefs() *infrav1.Metal3Machine {
	return newMetal3Machine(
		metal3machineName, m3mMetaWithOwnerRef(), nil, nil, false,
	)
}

func machineWithInfra() *clusterv1.Machine {
	return newMachine(clusterName, machineName, metal3machineName, "")
}

func machineWithBootstrap() *clusterv1.Machine {
	machine := newMachine(
		clusterName, machineName, metal3machineName, "",
	)
	machine.Spec.Bootstrap = clusterv1.Bootstrap{
		ConfigRef:      clusterv1.ContractVersionedObjectReference{},
		DataSecretName: &bootstrapDataSecretName,
	}
	machine.Status = clusterv1.MachineStatus{
		Deprecated: &clusterv1.MachineDeprecatedStatus{
			V1Beta1: &clusterv1.MachineV1Beta1DeprecatedStatus{
				Conditions: v1beta1BootstrapReadyTrue,
			},
		},
	}
	return machine
}

func machineWithDataSecret() *clusterv1.Machine {
	machine := newMachine(
		clusterName, machineName, metal3machineName, "",
	)
	machine.Spec.Bootstrap = clusterv1.Bootstrap{
		DataSecretName: &bootstrapDataSecretName,
	}
	machine.Status = clusterv1.MachineStatus{
		Deprecated: &clusterv1.MachineDeprecatedStatus{
			V1Beta1: &clusterv1.MachineV1Beta1DeprecatedStatus{
				Conditions: v1beta1BootstrapReadyTrue,
			},
		},
	}
	return machine
}

var _ = Describe("Reconcile metal3machine", func() {

	DescribeTable("Recovering stale host associations",
		func(provisioned, claimed bool) {
			ctx := context.TODO()
			machine := machineWithDataSecret()
			m3Machine := newMetal3Machine(metal3machineName, m3mMetaWithAnnotation(),
				&infrav1.Metal3MachineSpec{
					Image: infrav1.Image{URL: "https://example.com/image.qcow2"},
				},
				&infrav1.Metal3MachineStatus{FailureDomain: "rack-1"}, false)
			if provisioned {
				machine.Status.NodeRef = clusterv1.MachineNodeReference{Name: "original-node"}
				m3Machine.Spec.ProviderID = providerID
				m3Machine.Status.Initialization.Provisioned = ptr.To(true)
			}
			availableHost := newBareMetalHost("available-host", nil,
				&bmov1alpha1.BareMetalHostStatus{
					Provisioning: bmov1alpha1.ProvisionStatus{State: bmov1alpha1.StateAvailable},
				}, nil, false)
			objects := []client.Object{
				machine, m3Machine, availableHost,
				newCluster(clusterName, nil, nil),
				newMetal3Cluster(metal3ClusterName, nil, nil, nil, nil, false),
			}
			var claimedHost *bmov1alpha1.BareMetalHost
			if claimed {
				claimedHost = newBareMetalHost(baremetalhostName,
					&bmov1alpha1.BareMetalHostSpec{
						ConsumerRef: &corev1.ObjectReference{
							Name: "another-machine", Namespace: namespaceName,
							Kind: metal3MachineKind, APIVersion: infrav1.GroupVersion.String(),
						},
					}, &bmov1alpha1.BareMetalHostStatus{
						Provisioning: bmov1alpha1.ProvisionStatus{State: bmov1alpha1.StateAvailable},
					}, nil, false)
				objects = append(objects, claimedHost)
			}
			fakeClient := fake.NewClientBuilder().WithScheme(setupScheme()).
				WithObjects(objects...).WithStatusSubresource(objects...).Build()
			r := &Metal3MachineReconciler{
				Client: fakeClient, ManagerFactory: baremetal.NewManagerFactory(fakeClient),
				Log: logr.Discard(),
			}
			req := reconcile.Request{NamespacedName: types.NamespacedName{
				Name: metal3machineName, Namespace: namespaceName,
			}}

			for range 2 {
				result, err := r.Reconcile(ctx, req)
				Expect(err).NotTo(HaveOccurred())
				savedMachine := &infrav1.Metal3Machine{}
				Expect(fakeClient.Get(ctx, *getKey(metal3machineName), savedMachine)).To(Succeed())
				Expect(savedMachine.Status.FailureDomain).To(BeEmpty())
				Expect(fakeClient.Get(ctx, client.ObjectKeyFromObject(availableHost), availableHost)).To(Succeed())
				Expect(result.Requeue).To(BeTrue())
				Expect(result.RequeueAfter).To(Equal(requeueAfter))
				Expect(savedMachine.Annotations).To(HaveKeyWithValue(baremetal.HostAnnotation, namespaceName+"/"+baremetalhostName))
				Expect(savedMachine.Spec.ProviderID).To(Equal(m3Machine.Spec.ProviderID))
				Expect(ptr.Deref(savedMachine.Status.Initialization.Provisioned, false)).To(Equal(provisioned))
				condition := conditions.Get(savedMachine, infrav1.AssociateMetal3MachineMetaDataCondition)
				Expect(condition).NotTo(BeNil())
				Expect(condition.Status).To(Equal(metav1.ConditionFalse))
				Expect(availableHost.Spec.ConsumerRef).To(BeNil())
				if claimed {
					savedHost := &bmov1alpha1.BareMetalHost{}
					Expect(fakeClient.Get(ctx, *getKey(baremetalhostName), savedHost)).To(Succeed())
					Expect(savedHost.Spec).To(Equal(claimedHost.Spec))
				}
			}
			originalHost := newBareMetalHost(baremetalhostName, nil,
				&bmov1alpha1.BareMetalHostStatus{
					Provisioning: bmov1alpha1.ProvisionStatus{State: bmov1alpha1.StateAvailable},
				}, nil, false)
			if claimed {
				Expect(fakeClient.Get(ctx, *getKey(baremetalhostName), originalHost)).To(Succeed())
				originalHost.Spec.ConsumerRef = nil
				Expect(fakeClient.Update(ctx, originalHost)).To(Succeed())
			} else {
				Expect(fakeClient.Create(ctx, originalHost)).To(Succeed())
			}
			_, err := r.Reconcile(ctx, req)
			Expect(err).NotTo(HaveOccurred())
			Expect(fakeClient.Get(ctx, *getKey(baremetalhostName), originalHost)).To(Succeed())
			Expect(originalHost.Spec.ConsumerRef).NotTo(BeNil())
			Expect(originalHost.Spec.ConsumerRef.Name).To(Equal(metal3machineName))
			savedMachine := &infrav1.Metal3Machine{}
			Expect(fakeClient.Get(ctx, *getKey(metal3machineName), savedMachine)).To(Succeed())
			Expect(savedMachine.Annotations).To(HaveKeyWithValue(baremetal.HostAnnotation, namespaceName+"/"+baremetalhostName))
			Expect(savedMachine.Spec.ProviderID).To(Equal(m3Machine.Spec.ProviderID))
			Expect(fakeClient.Get(ctx, client.ObjectKeyFromObject(availableHost), availableHost)).To(Succeed())
			Expect(availableHost.Spec.ConsumerRef).To(BeNil())
			savedOwner := &clusterv1.Machine{}
			Expect(fakeClient.Get(ctx, *getKey(machineName), savedOwner)).To(Succeed())
			Expect(savedOwner.Status.NodeRef).To(Equal(machine.Status.NodeRef))
		},
		Entry("waits for a provisioning machine's missing host", false, false),
		Entry("waits for a provisioning machine's claimed host", false, true),
		Entry("waits for a provisioned machine's missing host", true, false),
		Entry("waits for a provisioned machine's claimed host", true, true),
	)

	type TestCaseReconcile struct {
		Objects                    []client.Object
		TargetObjects              []runtime.Object
		TargetClusterUnreachable   bool
		TargetNodeListFails        bool
		ErrorExpected              bool
		RequeueExpected            bool
		ErrorReasonExpected        bool
		ErrorReason                capierrors.MachineStatusError
		ErrorType                  error
		ConditionsExpected         []metav1.Condition
		ExpectedRequeueDuration    time.Duration
		LabelExpected              bool
		ClusterInfraReady          bool
		CheckBMFinalizer           bool
		CheckBMState               bool
		CheckBMProviderID          bool
		CheckBMProviderIDUnchanged bool
		CheckBootStrapReady        bool
		CheckBMHostCleaned         bool
		CheckBMHostProvisioned     bool
		ExpectedOnlineStatus       bool
	}

	DescribeTable("Reconcile tests",
		func(tc TestCaseReconcile) {
			testmachine := &clusterv1.Machine{}
			testcluster := &clusterv1.Cluster{}
			testBMmachine := &infrav1.Metal3Machine{}
			testBMHost := &bmov1alpha1.BareMetalHost{}
			oldProviderID := testBMmachine.Spec.ProviderID

			fakeClient := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(tc.Objects...).WithStatusSubresource(tc.Objects...).Build()
			mockCapiClientGetter := func(_ context.Context, _ client.Client, _ *clusterv1.Cluster) (
				clientcorev1.CoreV1Interface, error,
			) {
				if tc.TargetClusterUnreachable {
					return nil, errors.New("workload cluster unreachable")
				}
				clientset := clientfake.NewSimpleClientset(tc.TargetObjects...)
				if tc.TargetNodeListFails {
					clientset.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
						return true, nil, errors.New("unable to list nodes")
					})
				}
				return clientset.CoreV1(), nil
			}

			r := &Metal3MachineReconciler{
				Client:           fakeClient,
				ManagerFactory:   baremetal.NewManagerFactory(fakeClient),
				Log:              logr.Discard(),
				CapiClientGetter: mockCapiClientGetter,
				WatchFilterValue: "",
			}

			req := reconcile.Request{
				NamespacedName: types.NamespacedName{
					Name:      metal3machineName,
					Namespace: namespaceName,
				},
			}
			ctx := context.Background()
			res, err := r.Reconcile(ctx, req)
			_ = fakeClient.Get(context.TODO(), *getKey(machineName), testmachine)
			objMeta := testmachine.ObjectMeta
			_ = fakeClient.Get(context.TODO(), *getKey(clusterName), testcluster)
			_ = fakeClient.Get(context.TODO(), *getKey(metal3machineName), testBMmachine)
			_ = fakeClient.Get(context.TODO(), *getKey(baremetalhostName), testBMHost)

			if tc.ErrorExpected {
				Expect(err).To(HaveOccurred())
				if tc.ErrorType != nil {
					Expect(reflect.TypeOf(tc.ErrorType)).To(BeIdenticalTo(reflect.TypeOf(baremetal.RootCause(err))))
				}
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
			if tc.RequeueExpected {
				Expect(res.Requeue).To(BeTrue())
				Expect(res.RequeueAfter).To(Equal(tc.ExpectedRequeueDuration))
			} else {
				Expect(res.Requeue).To(BeFalse())
			}
			if tc.ErrorReasonExpected {
				Expect(testBMmachine.Status.Deprecated).NotTo(BeNil())
				Expect(testBMmachine.Status.Deprecated.V1Beta1).NotTo(BeNil())
				Expect(testBMmachine.Status.Deprecated.V1Beta1.FailureReason).NotTo(BeNil())
				Expect(tc.ErrorReason).To(Equal(*testBMmachine.Status.Deprecated.V1Beta1.FailureReason))
			}
			for _, condExp := range tc.ConditionsExpected {
				_ = fakeClient.Get(ctx, *getKey(metal3ClusterName), testBMmachine)
				condGot := conditions.Get(testBMmachine, condExp.Type)
				Expect(condGot).NotTo(BeNil(), fmt.Sprintf("Expected condition type=%s status=%s reason=%s", condExp.Type, string(condExp.Status), condExp.Reason))
				Expect(condGot.Status).To(Equal(condExp.Status))
				if condExp.Reason != "" {
					Expect(condGot.Reason).To(Equal(condExp.Reason))
				}
			}
			if tc.LabelExpected {
				Expect(objMeta.Labels[clusterv1.ClusterNameLabel]).NotTo(BeNil())
			}
			if tc.CheckBMFinalizer {
				Expect(baremetal.Contains(testBMmachine.Finalizers, infrav1.MachineFinalizer)).To(BeTrue())
			}
			if tc.CheckBMState {
				Expect(ptr.Deref(testBMmachine.Status.Initialization.Provisioned, false)).To(BeTrue())
			}
			if tc.CheckBMProviderID {
				Expect(testBMmachine.Spec.ProviderID).To(Equal(fmt.Sprintf("%s%s/%s/%s", baremetal.ProviderIDPrefix,
					testBMHost.ObjectMeta.Namespace, testBMHost.ObjectMeta.Name, testBMmachine.ObjectMeta.Name)))
				if tc.CheckBMProviderIDUnchanged {
					Expect(testBMmachine.Spec.ProviderID).To(Equal(oldProviderID))
				}
			}
			if tc.CheckBootStrapReady {
				// Expect(testmachine.Status.BootstrapReady).To(BeTrue())
				bootstrapReadyCondition := deprecatedv1beta1conditions.Get(testmachine, clusterv1.BootstrapReadyV1Beta1Condition)
				Expect(bootstrapReadyCondition.Status).To(Equal(corev1.ConditionTrue))
			} else {
				// Expect(testmachine.Status.BootstrapReady).To(BeFalse())
				bootstrapReadyCondition := deprecatedv1beta1conditions.Get(testmachine, clusterv1.BootstrapReadyV1Beta1Condition)
				Expect(bootstrapReadyCondition).To(BeNil())
			}
			if tc.CheckBMHostCleaned {
				Expect(testBMHost.Spec.Image).To(BeNil())
				Expect(testBMHost.Spec.UserData).To(BeNil())
				Expect(testBMHost.Spec.Online).To(Equal(tc.ExpectedOnlineStatus))
			}
			if tc.CheckBMHostProvisioned {
				Expect(testBMHost.Spec.Image.URL).Should(BeEquivalentTo(testBMmachine.Spec.Image.URL))
				Expect(testBMHost.Spec.Image.Checksum).Should(BeEquivalentTo(ptr.Deref(testBMmachine.Spec.Image.Checksum, "")))
				Expect(testBMHost.Spec.Image.DiskFormat).Should(BeEquivalentTo(&testBMmachine.Spec.Image.DiskFormat))
				if testBMmachine.Spec.Image.ChecksumType != "" {
					Expect(testBMHost.Spec.Image.ChecksumType).Should(BeEquivalentTo(testBMmachine.Spec.Image.ChecksumType))
				} else {
					Expect(testBMHost.Spec.Image.ChecksumType).Should(BeEquivalentTo(""))
				}
				Expect(testBMHost.Spec.UserData).NotTo(BeNil())
				Expect(testBMHost.Spec.ConsumerRef.Name).To(Equal(testBMmachine.Name))
			}
			if tc.ClusterInfraReady {
				infrastructureReadyCondition := deprecatedv1beta1conditions.Get(testcluster, clusterv1.InfrastructureReadyV1Beta1Condition)
				Expect(infrastructureReadyCondition.Status).To(Equal(corev1.ConditionTrue))
			} else {
				infrastructureReadyCondition := deprecatedv1beta1conditions.Get(testcluster, clusterv1.InfrastructureReadyV1Beta1Condition)
				if infrastructureReadyCondition != nil {
					Expect(infrastructureReadyCondition.Status).To(Equal(corev1.ConditionFalse))
				}
			}
		},
		//Given: machine with a metal3machine in Spec.Infra. No metal3machine object
		//Expected: No error. NotFound error is consumed by reconciler and returns nil.
		Entry("Should not return an error when metal3machine is not found",
			TestCaseReconcile{
				Objects: []client.Object{
					newMachine(clusterName, machineName, metal3machineName, ""),
				},
				ErrorExpected:   false,
				RequeueExpected: false,
			},
		),
		//Given: metal3machine with OwnerRef not set.
		//Expected: No error. Reconciler waits for  Machine Controller to set OwnerRef
		Entry("Should not return an error if OwnerRef is not set on Metal3Cluster",
			TestCaseReconcile{
				Objects: []client.Object{
					newMetal3Machine(metal3machineName, nil, nil, nil, false),
				},
				ErrorExpected:   false,
				RequeueExpected: false,
			},
		),
		//Given: metal3machine with OwnerRef set, No Machine object.
		//Expected: Error. Machine not found.
		Entry("Should return an error when Machine cannot be found",
			TestCaseReconcile{
				Objects: []client.Object{
					metal3machineWithOwnerRefs(),
				},
				ErrorExpected:   true,
				ErrorType:       &apierrors.StatusError{},
				RequeueExpected: false,
			},
		),
		//Given: Machine with cluster label. but no Cluster object.
		//Expected: Error. Cluster not found
		Entry("Should return an error when owner Cluster cannot be found",
			TestCaseReconcile{
				Objects: []client.Object{
					metal3machineWithOwnerRefs(),
					machineWithInfra(),
				},
				ErrorExpected:       false,
				ErrorReasonExpected: true,
				ErrorReason:         "",
				RequeueExpected:     false,
				ConditionsExpected: []metav1.Condition{
					{
						Type:   infrav1.AssociateBareMetalHostCondition,
						Status: metav1.ConditionFalse,
						Reason: infrav1.WaitingForClusterInfrastructureReadyReason,
					},
				},
			},
		),
		//Given: Machine, Metal3Machine, Cluster. No Metal3Cluster. Cluster Infra not ready
		//Expected: No Error. it should wait and not return error. Condition AssociateBMHCondition should be false with WaitingForClusterInfrastructureReason.
		Entry("Should not return an error when owner Cluster infrastructure is not ready",
			TestCaseReconcile{
				Objects: []client.Object{
					newCluster(clusterName, nil, &clusterv1.ClusterStatus{
						Conditions: []metav1.Condition{
							{
								Type:   clusterv1.InfrastructureReadyCondition,
								Status: metav1.ConditionFalse,
							},
						},
					}),
					metal3machineWithOwnerRefs(),
					machineWithInfra(),
				},
				ErrorExpected:     false,
				RequeueExpected:   false,
				ClusterInfraReady: false,
				ConditionsExpected: []metav1.Condition{
					{
						Type:   infrav1.AssociateBareMetalHostCondition,
						Status: metav1.ConditionFalse,
						Reason: infrav1.WaitingForClusterInfrastructureReadyReason,
					},
					{
						Type:   infrav1.Metal3MachineReadyCondition,
						Status: metav1.ConditionFalse,
					},
				},
			},
		),
		//Given: Machine, Metal3Machine, Cluster, Metal3Cluster. Bootstrap is not Ready.
		//Expected: No Error. Condition AssociateBMHCondition should be false with WaitingForBootstrapReadyReason.
		Entry("Should not return an error when machine bootstrap data is not ready",
			TestCaseReconcile{
				Objects: []client.Object{
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, nil, nil, nil, nil, false),
					metal3machineWithOwnerRefs(),
					machineWithInfra(),
				},
				ErrorExpected:       false,
				RequeueExpected:     false,
				ClusterInfraReady:   true,
				CheckBootStrapReady: false,
				ConditionsExpected: []metav1.Condition{
					{
						Type:   infrav1.AssociateBareMetalHostCondition,
						Status: metav1.ConditionFalse,
						Reason: infrav1.WaitingForBootstrapDataReason,
					},
					{
						Type:   infrav1.Metal3MachineReadyCondition,
						Status: metav1.ConditionFalse,
					},
				},
			},
		),
		//Given: Machine, Metal3Machine, Cluster. No Metal3Cluster. Cluster Infra ready
		//Expected: No error. Reconciler should wait for BMC Controller to create the BMCluster
		Entry("Should not return an error when owner Cluster infrastructure is ready and BMCluster does not exist",
			TestCaseReconcile{
				Objects: []client.Object{
					metal3machineWithOwnerRefs(),
					machineWithInfra(),
					newCluster(clusterName, nil, nil),
				},
				ErrorExpected:     false,
				RequeueExpected:   false,
				ClusterInfraReady: true,
			},
		),
		//Given: Machine, Metal3Machine (No Spec/Status), Cluster, Metal3Cluster. Cluster Infra ready
		//Expected: No error. Reconciler should set Finalizer on Metal3Machine
		Entry("Should not return an error when owner Cluster infrastructure is ready and BMCluster exist",
			TestCaseReconcile{
				Objects: []client.Object{
					metal3machineWithOwnerRefs(),
					machineWithInfra(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, nil, nil, nil, nil, false),
				},
				ErrorExpected:           false,
				RequeueExpected:         false,
				ExpectedRequeueDuration: requeueAfter,
				ClusterInfraReady:       true,
				CheckBMFinalizer:        true,
			},
		),
		//Given: Machine, Metal3Machine (No Spec/Status), Cluster, Metal3Cluster.
		// Cluster.Spec.Paused=true
		//Expected: Requeue Expected, set AssociateBMHCondition to Metal3MachinePaused
		Entry("Should requeue when owner Cluster is paused",
			TestCaseReconcile{
				Objects: []client.Object{
					metal3machineWithOwnerRefs(),
					machineWithInfra(),
					newCluster(clusterName, clusterPauseSpec(), nil),
					newMetal3Cluster(metal3ClusterName, nil, nil, nil, nil, false),
				},
				ErrorExpected:           false,
				RequeueExpected:         true,
				ExpectedRequeueDuration: requeueAfter,
				ClusterInfraReady:       true,
				ConditionsExpected: []metav1.Condition{
					{
						Type:   clusterv1.PausedCondition,
						Status: metav1.ConditionTrue,
						Reason: clusterv1.PausedReason,
					},
					{
						Type:   infrav1.Metal3MachineReadyCondition,
						Status: metav1.ConditionFalse,
					},
				},
			},
		),
		//Given: Machine, Metal3Machine (No Spec/Status), Cluster, Metal3Cluster.
		// Metal3Machine has cluster.x-k8s.io/paused annotation
		//Expected: Requeue Expected
		Entry("Should requeue when Metal3Machine has paused annotation",
			TestCaseReconcile{
				Objects: []client.Object{
					newMetal3Machine(metal3machineName, nil, nil, nil, true),
					machineWithInfra(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, nil, nil, nil, nil, false),
				},
				ErrorExpected:           false,
				RequeueExpected:         true,
				ExpectedRequeueDuration: requeueAfter,
				ClusterInfraReady:       true,
			},
		),
		//Given: M3Machine (Spec: Provider ID, Status: Ready), BMHost(Provisioned).
		//Expected: Since BMH is in provisioned state, nothing will happen since machine. bootstrapReady is false.
		Entry("Should not return an error when metal3machine is deployed",
			TestCaseReconcile{
				Objects: []client.Object{
					newMetal3Machine(metal3machineName, m3mMetaWithAnnotation(),
						&infrav1.Metal3MachineSpec{
							ProviderID: providerID,
						},
						&infrav1.Metal3MachineStatus{
							Initialization: infrav1.Metal3MachineInitializationStatus{
								Provisioned: ptr.To(true),
							},
						},
						false,
					),
					machineWithInfra(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, nil, nil, nil, nil, false),
					newBareMetalHost(baremetalhostName, nil, nil, nil, false),
				},
				ErrorExpected:       false,
				RequeueExpected:     false,
				ClusterInfraReady:   true,
				CheckBMFinalizer:    true,
				CheckBMState:        true,
				CheckBootStrapReady: false,
			},
		),
		//Given: Machine has Bootstrap data available while M3Machine has no Host Annotation
		// BMH is in available state
		//Expected: Requeue Expected
		//			BMHost.Spec.Image = BMmachine.Spec.Image,
		// 			BMHost.Spec.UserData is populated
		// 			Expect BMHost.Spec.ConsumerRef.Name = BMmachine.Name
		Entry("Should set BMH Spec in correct state and requeue when all objects are available but no annotation, BMH state is available",
			TestCaseReconcile{
				Objects: []client.Object{

					newMetal3Machine(
						metal3machineName, m3mMetaWithOwnerRef(), &infrav1.Metal3MachineSpec{
							Image: infrav1.Image{
								Checksum: ptr.To("http://172.22.0.1/images/rhcos-ootpa-latest.qcow2.sha256sum"),
								URL:      "http://172.22.0.1/images/rhcos-ootpa-latest.qcow2",
								// Checking the pointers,
								// CheckBMHostProvisioned is true
								ChecksumType: "sha512",
								DiskFormat:   "raw",
							},
						}, nil, false,
					),
					machineWithBootstrap(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, nil, nil, nil, nil, false),
					newBareMetalHost(baremetalhostName, nil, &bmov1alpha1.BareMetalHostStatus{
						Provisioning: bmov1alpha1.ProvisionStatus{
							State: bmov1alpha1.StateAvailable,
						},
					}, nil, false),
				},
				ErrorExpected:           false,
				RequeueExpected:         false,
				ExpectedRequeueDuration: requeueAfter,
				ClusterInfraReady:       true,
				CheckBMFinalizer:        true,
				CheckBootStrapReady:     true,
				CheckBMHostProvisioned:  true,
			},
		),
		//Given: Machine has Bootstrap data available while M3Machine has no Host Annotation
		// BMH is in ready state
		//Expected: Requeue Expected
		//			BMHost.Spec.Image = BMmachine.Spec.Image,
		// 			BMHost.Spec.UserData is populated
		// 			Expect BMHost.Spec.ConsumerRef.Name = BMmachine.Name
		Entry("Should set BMH Spec in correct state and requeue when all objects are available but no annotation",
			TestCaseReconcile{
				Objects: []client.Object{

					newMetal3Machine(
						metal3machineName, m3mMetaWithOwnerRef(), &infrav1.Metal3MachineSpec{
							Image: infrav1.Image{
								Checksum: ptr.To("http://172.22.0.1/images/rhcos-ootpa-latest.qcow2.sha256sum"),
								URL:      "http://172.22.0.1/images/rhcos-ootpa-latest.qcow2",
								// No ChecksumType and DiskFormat given to test without them
								// CheckBMHostProvisioned is true
							},
						}, nil, false,
					),
					machineWithBootstrap(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, nil, nil, nil, nil, false),
					newBareMetalHost(baremetalhostName, nil, &bmov1alpha1.BareMetalHostStatus{
						Provisioning: bmov1alpha1.ProvisionStatus{
							State: bmov1alpha1.StateReady,
						},
					}, nil, false),
				},
				ErrorExpected:           false,
				RequeueExpected:         false,
				ExpectedRequeueDuration: requeueAfter,
				ClusterInfraReady:       true,
				CheckBMFinalizer:        true,
				CheckBootStrapReady:     true,
				CheckBMHostProvisioned:  true,
			},
		),
		//Given: Machine(with Bootstrap data), M3Machine (Annotation Given, no provider ID), BMH (provisioned)
		//Expected: No Error, BMH.Spec.ProviderID is set properly based on "metal3://<namespace>/<bmh-name>/<m3m-name>".
		Entry("Should set ProviderID when bootstrap data is available, ProviderID is not given, BMH is provisioned",
			TestCaseReconcile{
				Objects: []client.Object{
					newMetal3Machine(
						metal3machineName, m3mMetaWithAnnotation(),
						&infrav1.Metal3MachineSpec{
							Image: infrav1.Image{
								Checksum: ptr.To("http://172.22.0.1/images/rhcos-ootpa-latest.qcow2.sha256sum"),
								URL:      "http://172.22.0.1/images/rhcos-ootpa-latest.qcow2",
							},
						}, nil, false,
					),
					machineWithBootstrap(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, nil, nil, nil, nil, false),
					newBareMetalHost(baremetalhostName, nil, nil, nil, false),
				},
				TargetObjects: []runtime.Object{
					&corev1.Node{
						ObjectMeta: metav1.ObjectMeta{
							Name: "node-0",
							Labels: map[string]string{
								"metal3.io/uuid": "63856098-4b80-11ec-81d3-0242ac130003",
							},
						},
						Spec: corev1.NodeSpec{},
					},
				},
				ErrorExpected:       false,
				RequeueExpected:     false,
				ClusterInfraReady:   true,
				CheckBMFinalizer:    true,
				CheckBMProviderID:   true,
				CheckBootStrapReady: true,
				ConditionsExpected: []metav1.Condition{
					{
						Type:   infrav1.AssociateBareMetalHostCondition,
						Status: metav1.ConditionTrue,
					},
				},
			},
		),
		//Given: Machine(with Bootstrap data), M3Machine (Annotation Given, provider ID set), BMH (provisioned)
		//Expected: No Error, BMH.Spec.ProviderID is set properly (unchanged)
		Entry("Should set ProviderID when bootstrap data is available, ProviderID is given, BMH is provisioned",
			TestCaseReconcile{
				Objects: []client.Object{
					newMetal3Machine(
						metal3machineName, m3mMetaWithAnnotation(),
						&infrav1.Metal3MachineSpec{
							ProviderID: providerID,
							Image: infrav1.Image{
								Checksum: ptr.To("http://172.22.0.1/images/rhcos-ootpa-latest.qcow2.sha256sum"),
								URL:      "http://172.22.0.1/images/rhcos-ootpa-latest.qcow2",
							},
						}, nil, false,
					),
					machineWithBootstrap(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, nil, nil, nil, nil, false),
					newBareMetalHost(baremetalhostName, nil, nil, nil, false),
				},
				TargetObjects: []runtime.Object{
					&corev1.Node{
						ObjectMeta: metav1.ObjectMeta{
							Name: "node-0",
						},
						Spec: corev1.NodeSpec{},
					},
					&corev1.Node{
						ObjectMeta: metav1.ObjectMeta{
							Name: "node-1",
							Labels: map[string]string{
								baremetal.ProviderLabelPrefix: string(defaultBMHUID),
							},
						},
						Spec: corev1.NodeSpec{},
					},
				},
				ErrorExpected:       false,
				RequeueExpected:     false,
				ClusterInfraReady:   true,
				CheckBMFinalizer:    true,
				CheckBMProviderID:   true,
				CheckBootStrapReady: true,
				ConditionsExpected: []metav1.Condition{
					{
						Type:   infrav1.AssociateBareMetalHostCondition,
						Status: metav1.ConditionTrue,
					},
					{
						Type:   infrav1.AssociateMetal3MachineMetaDataCondition,
						Status: metav1.ConditionTrue,
					},
					{
						Type:   infrav1.Metal3MachineReadyCondition,
						Status: metav1.ConditionTrue,
					},
				},
			},
		),
		// Given: Machine(with Bootstrap data), M3Machine (Annotation Given, no provider ID), BMH (provisioning)
		// Expected: No Error, Requeue expected
		// BMH.Spec.ProviderID is not set based on "metal3://<namespace>/<bmh-name>/<m3m-name>" since BMH is in provisioning
		Entry("Should requeue when bootstrap data is available, ProviderID is not given, BMH is provisioning",
			TestCaseReconcile{
				Objects: []client.Object{
					newMetal3Machine(metal3machineName, m3mMetaWithAnnotation(), &infrav1.Metal3MachineSpec{
						Image: infrav1.Image{
							Checksum: ptr.To("http://172.22.0.1/images/rhcos-ootpa-latest.qcow2.sha256sum"),
							URL:      "http://172.22.0.1/images/rhcos-ootpa-latest.qcow2",
						},
					}, nil, false),
					machineWithBootstrap(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, nil, nil, nil, nil, false),
					newBareMetalHost(baremetalhostName, nil, &bmov1alpha1.BareMetalHostStatus{
						Provisioning: bmov1alpha1.ProvisionStatus{
							State: bmov1alpha1.StateProvisioning,
						},
					}, nil, false),
				},
				ErrorExpected:           false,
				RequeueExpected:         false,
				ExpectedRequeueDuration: requeueAfter,
				ClusterInfraReady:       true,
				CheckBMFinalizer:        true,
				CheckBootStrapReady:     true,
			},
		),

		// ------------- Cloud Provider
		// ------------- Bootstrap
		// ------------- Hostname look up

		// should set ProviderID on Node when
		//   - cloud provider is disabled
		//   - kubeadm/node labels disabled
		Entry("Should set ProviderID on Node when matching by hostname",
			TestCaseReconcile{
				Objects: []client.Object{
					newMetal3Machine(metal3machineName, m3mMetaWithAnnotation(), &infrav1.Metal3MachineSpec{
						ProviderID: "abc",
						Image: infrav1.Image{
							Checksum: ptr.To("http://172.22.0.1/images/rhcos-ootpa-latest.qcow2.sha256sum"),
							URL:      "http://172.22.0.1/images/rhcos-ootpa-latest.qcow2",
						},
					}, &infrav1.Metal3MachineStatus{
						Initialization: infrav1.Metal3MachineInitializationStatus{
							Provisioned: ptr.To(true),
						},
						// NOTE: Addresses will be populated from BMH
					}, false),
					machineWithDataSecret(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, nil, &infrav1.Metal3ClusterSpec{
						CloudProviderEnabled: ptr.To(false),
					}, nil, nil, false),
					newBareMetalHost(baremetalhostName, nil, &bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							Hostname: "example.com",
						},
						Provisioning: bmov1alpha1.ProvisionStatus{
							State: bmov1alpha1.StateProvisioned,
						},
					}, nil, false),
				},
				TargetObjects: []runtime.Object{
					&corev1.Node{
						ObjectMeta: metav1.ObjectMeta{
							Name: "node-0",
							Labels: map[string]string{
								"kubernetes.io/hostname": "example.com",
							},
						},
						Spec: corev1.NodeSpec{},
					},
				},
				ErrorExpected:       false,
				RequeueExpected:     false,
				ClusterInfraReady:   true,
				CheckBootStrapReady: true,
			},
		),

		// should not return error when setting ProviderID on Node and
		//   - cloud provider is disabled
		//   - kubeadm disabled
		//   - Node is not ready yet
		Entry("Should not return error when setting ProviderID and Node is not ready",
			TestCaseReconcile{
				Objects: []client.Object{
					newMetal3Machine(metal3machineName, m3mMetaWithAnnotation(), &infrav1.Metal3MachineSpec{
						ProviderID: "abc",
						Image: infrav1.Image{
							Checksum: ptr.To("http://172.22.0.1/images/rhcos-ootpa-latest.qcow2.sha256sum"),
							URL:      "http://172.22.0.1/images/rhcos-ootpa-latest.qcow2",
						},
					}, &infrav1.Metal3MachineStatus{
						Initialization: infrav1.Metal3MachineInitializationStatus{
							Provisioned: ptr.To(true),
						},
						// NOTE: Addresses will be populated from BMH
					}, false),
					machineWithDataSecret(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, nil, &infrav1.Metal3ClusterSpec{
						CloudProviderEnabled: ptr.To(false),
					}, nil, nil, false),
					newBareMetalHost(baremetalhostName, nil, &bmov1alpha1.BareMetalHostStatus{
						HardwareDetails: &bmov1alpha1.HardwareDetails{
							Hostname: "example.com",
						},
						Provisioning: bmov1alpha1.ProvisionStatus{
							State: bmov1alpha1.StateProvisioned,
						},
					}, nil, false),
				},
				ErrorExpected:           false,
				RequeueExpected:         true,
				ExpectedRequeueDuration: requeueAfter,
				ClusterInfraReady:       true,
				CheckBootStrapReady:     true,
			},
		),
		//Given: metal3machine with annotation to a BMH provisioned, machine with
		// bootstrap data, no target cluster node available
		//Expected: no error, requeuing. Default ProviderID should be set.
		Entry("Should requeue when patching an unavailable node",
			TestCaseReconcile{
				Objects: []client.Object{
					newMetal3Machine(metal3machineName, m3mMetaWithAnnotation(), nil, nil, false),
					machineWithBootstrap(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, bmcOwnerRef(), bmcSpec(), nil, nil, false),
					newBareMetalHost(baremetalhostName, nil, nil, nil, false),
				},
				ErrorExpected:           false,
				RequeueExpected:         true,
				ExpectedRequeueDuration: requeueAfter,
				ClusterInfraReady:       true,
				CheckBMFinalizer:        true,
				CheckBMState:            true,
				CheckBMProviderID:       true,
				CheckBootStrapReady:     true,
				ConditionsExpected: []metav1.Condition{
					{
						Type:   infrav1.AssociateBareMetalHostCondition,
						Status: metav1.ConditionTrue,
					},
				},
			},
		),
		//Given: metal3machine with annotation to a BMH provisioned, machine with
		// bootstrap data, target cluster not reachable
		//Expected: no error, requeuing. Default ProviderID should be set.
		Entry("Should set default ProviderID when the target cluster is unreachable",
			TestCaseReconcile{
				Objects: []client.Object{
					newMetal3Machine(metal3machineName, m3mMetaWithAnnotation(), nil, nil, false),
					machineWithBootstrap(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, bmcOwnerRef(), bmcSpec(), nil, nil, false),
					newBareMetalHost(baremetalhostName, nil, nil, nil, false),
				},
				TargetClusterUnreachable: true,
				ErrorExpected:            false,
				RequeueExpected:          true,
				ExpectedRequeueDuration:  requeueAfter,
				ClusterInfraReady:        true,
				CheckBMFinalizer:         true,
				CheckBMState:             true,
				CheckBMProviderID:        true,
				CheckBootStrapReady:      true,
			},
		),
		//Given: metal3machine with annotation to a BMH provisioned, machine with
		// bootstrap data, listing target cluster nodes fails
		//Expected: no error, requeuing. Default ProviderID should be set.
		Entry("Should set default ProviderID when listing target cluster nodes fails",
			TestCaseReconcile{
				Objects: []client.Object{
					newMetal3Machine(metal3machineName, m3mMetaWithAnnotation(), nil, nil, false),
					machineWithBootstrap(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, bmcOwnerRef(), bmcSpec(), nil, nil, false),
					newBareMetalHost(baremetalhostName, nil, nil, nil, false),
				},
				TargetNodeListFails:     true,
				ErrorExpected:           false,
				RequeueExpected:         true,
				ExpectedRequeueDuration: requeueAfter,
				ClusterInfraReady:       true,
				CheckBMFinalizer:        true,
				CheckBMState:            true,
				CheckBMProviderID:       true,
				CheckBootStrapReady:     true,
			},
		),
		//Given: metal3machine with annotation to a BMH provisioned, machine with
		// bootstrap data, target cluster node available
		//Expected: no error, no requeue. ProviderID should be set.
		Entry("Should not requeue when patching an available node",
			TestCaseReconcile{
				Objects: []client.Object{
					newMetal3Machine(metal3machineName, m3mMetaWithAnnotation(), nil, nil, false),
					machineWithBootstrap(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, bmcOwnerRef(), bmcSpec(), nil, nil, false),
					newBareMetalHost(baremetalhostName, nil, nil, nil, false),
				},
				TargetObjects: []runtime.Object{
					&corev1.Node{
						ObjectMeta: metav1.ObjectMeta{
							Name: "node-0",
							Labels: map[string]string{
								baremetal.ProviderLabelPrefix: string(defaultBMHUID),
							},
						},
						Spec: corev1.NodeSpec{},
					},
				},
				ErrorExpected:       false,
				RequeueExpected:     false,
				ClusterInfraReady:   true,
				CheckBMFinalizer:    true,
				CheckBMProviderID:   true,
				CheckBootStrapReady: true,
			},
		),
		//Given: Deletion timestamp on M3Machine, No BMHost Given
		//Expected: Delete is reconciled,M3Machine Finalizer is removed
		Entry("Should not return an error and finish deletion of Metal3Machine",
			TestCaseReconcile{
				Objects: []client.Object{
					userDataSecret(),
					newMetal3Machine(metal3machineName, m3mMetaWithDeletion(),
						m3mSpecWithSecret(), nil, false,
					),
					machineWithInfra(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, nil, nil, nil, nil, false),
				},
				ErrorExpected:     false,
				RequeueExpected:   false,
				ClusterInfraReady: true,
				CheckBMFinalizer:  false,
			},
		),
		//Given: Deletion timestamp on M3Machine, BMHost Given
		//Expected: Requeue Expected
		//          Delete is reconciled. BMH should be deprovisioned
		Entry("Should not return an error and deprovision bmh",
			TestCaseReconcile{
				Objects: []client.Object{
					userDataSecret(),
					newMetal3Machine(metal3machineName,
						m3mMetaWithAnnotationDeletion(), m3mSpecWithSecret(), nil, false,
					),
					machineWithInfra(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, nil, nil, nil, nil, false),
					newBareMetalHost(baremetalhostName, &bmov1alpha1.BareMetalHostSpec{
						ConsumerRef: &corev1.ObjectReference{
							Name:       metal3machineName,
							Namespace:  namespaceName,
							Kind:       metal3MachineKind,
							APIVersion: infrav1.GroupVersion.String(),
						},
						Online:                true,
						AutomatedCleaningMode: "metadata",
					}, &bmov1alpha1.BareMetalHostStatus{}, nil, false),
				},
				ErrorExpected:           false,
				RequeueExpected:         true,
				ExpectedRequeueDuration: time.Second * 0,
				ClusterInfraReady:       true,
				CheckBMHostCleaned:      true,
				ExpectedOnlineStatus:    false,
			},
		),
		// Our test Given: Machine, M3Machine(with incorrect Annotation), Cluster, Metal3Cluster.
		// Expected: set AssociateBMHCondition to PauseAnnotationRemoveFailed, do not return error.
		Entry("Should not return an error when Pause Annotation is not removed, set AssociateBMHCondition to PauseAnnotationRemoveFailed",
			TestCaseReconcile{
				Objects: []client.Object{
					newMetal3Machine(metal3machineName, m3mMetaWithIncorrectAnnotation(), nil, nil, false),
					machineWithBootstrap(),
					newCluster(clusterName, nil, nil),
					newMetal3Cluster(metal3ClusterName, nil, nil, nil, nil, false),
				},
				ErrorExpected:           false,
				RequeueExpected:         false,
				CheckBootStrapReady:     true,
				ClusterInfraReady:       true,
				ExpectedRequeueDuration: time.Second * 0,
				ConditionsExpected: []metav1.Condition{
					{
						Type:   clusterv1.PausedCondition,
						Status: metav1.ConditionFalse,
						Reason: infrav1.BareMetalHostPauseAnnotationRemoveFailedReason,
					},
					{
						Type:   infrav1.Metal3MachineReadyCondition,
						Status: metav1.ConditionFalse,
					},
				},
			},
		),
		// Our test Given: Machine, M3Machine(with incorrect Annotation), Cluster(paused), Metal3Cluster.
		// Expected: set AssociateBMHCondition to PauseAnnotationSetFailed, do not return error.
		Entry("Should not return an error when SetPauseAnnotation failed, should set Condition to PauseAnnotationSetFailed",
			TestCaseReconcile{
				Objects: []client.Object{
					newMetal3Machine(metal3machineName, m3mMetaWithIncorrectAnnotation(), nil, nil, false),
					machineWithBootstrap(),
					newCluster(clusterName, clusterPauseSpec(), nil),
					newMetal3Cluster(metal3ClusterName, nil, nil, nil, nil, false),
				},
				ErrorExpected:           false,
				RequeueExpected:         false,
				CheckBootStrapReady:     true,
				ClusterInfraReady:       true,
				ExpectedRequeueDuration: time.Second * 0,
				ConditionsExpected: []metav1.Condition{
					{
						Type:   clusterv1.PausedCondition,
						Status: metav1.ConditionFalse,
						Reason: infrav1.BareMetalHostPauseAnnotationSetFailedReason,
					},
					{
						Type:   infrav1.Metal3MachineReadyCondition,
						Status: metav1.ConditionFalse,
					},
				},
			},
		),
	)
})
