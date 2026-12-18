/*
Copyright 2019 The Kubernetes Authors.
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
	"time"

	"github.com/go-logr/logr"
	bmov1alpha1 "github.com/metal3-io/baremetal-operator/apis/metal3.io/v1alpha1"
	infrav1 "github.com/metal3-io/cluster-api-provider-metal3/api/v1beta2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	_ "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clientfake "k8s.io/client-go/kubernetes/fake"
	clientcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	storagev1client "k8s.io/client-go/kubernetes/typed/storage/v1"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/collections"
	"sigs.k8s.io/cluster-api/util/conditions"
	deprecatedv1beta1conditions "sigs.k8s.io/cluster-api/util/conditions/deprecated/v1beta1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type testCaseRemediationManager struct {
	Metal3Remediation *infrav1.Metal3Remediation
	Metal3Machine     *infrav1.Metal3Machine
	Machine           *clusterv1.Machine
	ExpectSuccess     bool
}

var _ = Describe("Metal3Remediation manager", func() {

	var fakeClient client.Client

	BeforeEach(func() {
		fakeClient = fake.NewClientBuilder().WithScheme(setupScheme()).Build()
	})

	Describe("Test New Remediation Manager", func() {

		DescribeTable("Test NewRemediationManager",
			func(tc testCaseRemediationManager) {
				_, err := NewRemediationManager(fakeClient, nil, nil,
					tc.Metal3Remediation,
					tc.Metal3Machine,
					tc.Machine,
					logr.Discard(),
				)
				if tc.ExpectSuccess {
					Expect(err).NotTo(HaveOccurred())
				} else {
					Expect(err).To(HaveOccurred())
				}
			},
			Entry("All fields defined", testCaseRemediationManager{
				Metal3Remediation: &infrav1.Metal3Remediation{},
				Metal3Machine:     &infrav1.Metal3Machine{},
				Machine:           &clusterv1.Machine{},
				ExpectSuccess:     true,
			}),
			Entry("None of the fields defined", testCaseRemediationManager{
				Metal3Remediation: nil,
				Metal3Machine:     nil,
				Machine:           nil,
				ExpectSuccess:     true,
			}),
		)
	})

	DescribeTable("Test Finalizers",
		func(tc testCaseRemediationManager) {
			remediationMgr, err := NewRemediationManager(nil, nil, nil, tc.Metal3Remediation, nil, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			Expect(remediationMgr.HasFinalizer()).To(BeFalse())
			remediationMgr.SetFinalizer()
			Expect(remediationMgr.HasFinalizer()).To(BeTrue())

			Expect(tc.Metal3Remediation.ObjectMeta.Finalizers).To(ContainElement(
				infrav1.RemediationFinalizer,
			))

			remediationMgr.UnsetFinalizer()

			Expect(tc.Metal3Remediation.ObjectMeta.Finalizers).NotTo(ContainElement(
				infrav1.RemediationFinalizer,
			))
		},
		Entry("No finalizers", testCaseRemediationManager{
			Metal3Remediation: &infrav1.Metal3Remediation{},
		}),
		Entry("Additional finalizers", testCaseRemediationManager{
			Metal3Remediation: &infrav1.Metal3Remediation{
				ObjectMeta: metav1.ObjectMeta{
					Finalizers: []string{"foo"},
				},
			},
		}),
	)

	type testCaseRetryLimitSet struct {
		Metal3Remediation *infrav1.Metal3Remediation
		ExpectTrue        bool
	}

	DescribeTable("Test if Retry Limit is set",
		func(tc testCaseRetryLimitSet) {
			remediationMgr, err := NewRemediationManager(nil, nil, nil, tc.Metal3Remediation, nil, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			retryLimitIsSet := remediationMgr.RetryLimitIsSet()

			Expect(retryLimitIsSet).To(Equal(tc.ExpectTrue))
		},
		Entry("retry limit is set", testCaseRetryLimitSet{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Spec: infrav1.Metal3RemediationSpec{
					Strategy: &infrav1.RemediationStrategy{
						Type:       "",
						RetryLimit: 1,
					},
				},
			},
			ExpectTrue: true,
		}),
		Entry("retry limit is set to 0", testCaseRetryLimitSet{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Spec: infrav1.Metal3RemediationSpec{
					Strategy: &infrav1.RemediationStrategy{
						Type:       "",
						RetryLimit: 0,
					},
				},
			},
			ExpectTrue: false,
		}),
		Entry("retry limit is set to less than 0", testCaseRetryLimitSet{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Spec: infrav1.Metal3RemediationSpec{
					Strategy: &infrav1.RemediationStrategy{
						Type:       "",
						RetryLimit: -1,
					},
				},
			},
			ExpectTrue: false,
		}),
		Entry("retry limit is not set", testCaseRetryLimitSet{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Spec: infrav1.Metal3RemediationSpec{
					Strategy: &infrav1.RemediationStrategy{
						Type: "",
					},
				},
			},
			ExpectTrue: false,
		}),
	)

	DescribeTable("Test if Retry Limit is reached",
		func(tc testCaseRetryLimitSet) {
			remediationMgr, err := NewRemediationManager(nil, nil, nil, tc.Metal3Remediation, nil, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			retryLimitIsSet := remediationMgr.HasReachRetryLimit()

			Expect(retryLimitIsSet).To(Equal(tc.ExpectTrue))
		},
		Entry("retry limit is reached", testCaseRetryLimitSet{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Spec: infrav1.Metal3RemediationSpec{
					Strategy: &infrav1.RemediationStrategy{
						Type:       "",
						RetryLimit: 1,
					},
				},
				Status: infrav1.Metal3RemediationStatus{
					Phase:          "",
					RetryCount:     1,
					LastRemediated: &metav1.Time{},
				},
			},
			ExpectTrue: true,
		}),
		Entry("retry limit is not reached", testCaseRetryLimitSet{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Spec: infrav1.Metal3RemediationSpec{
					Strategy: &infrav1.RemediationStrategy{
						Type:       "",
						RetryLimit: 1,
					},
				},
				Status: infrav1.Metal3RemediationStatus{
					Phase:          "",
					RetryCount:     0,
					LastRemediated: &metav1.Time{},
				},
			},
			ExpectTrue: false,
		}),
		Entry("retry limit is not set so limit is reached", testCaseRetryLimitSet{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Spec: infrav1.Metal3RemediationSpec{
					Strategy: &infrav1.RemediationStrategy{
						Type:       "",
						RetryLimit: 0,
					},
				},
				Status: infrav1.Metal3RemediationStatus{
					Phase:          "",
					RetryCount:     0,
					LastRemediated: &metav1.Time{},
				},
			},
			ExpectTrue: true,
		}),
	)

	type testCaseEnsureOnlineStatus struct {
		Host              *bmov1alpha1.BareMetalHost
		Metal3Remediation *infrav1.Metal3Remediation
		ExpectTrue        bool
	}

	DescribeTable("Test OnlineStatus",
		func(tc testCaseEnsureOnlineStatus) {
			remediationMgr, err := NewRemediationManager(nil, nil, nil, tc.Metal3Remediation, nil, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			onlineStatus := remediationMgr.OnlineStatus(tc.Host)
			if tc.ExpectTrue {
				Expect(onlineStatus).To(BeTrue())
			} else {
				Expect(onlineStatus).To(BeFalse())
			}
		},
		Entry(" Online field in spec is set to false", testCaseEnsureOnlineStatus{
			Host: &bmov1alpha1.BareMetalHost{
				Spec: bmov1alpha1.BareMetalHostSpec{
					Online: false,
				},
			},
			ExpectTrue: false,
		}),
		Entry(" Online field in spec is set to true", testCaseEnsureOnlineStatus{
			Host: &bmov1alpha1.BareMetalHost{
				Spec: bmov1alpha1.BareMetalHostSpec{
					Online: true,
				},
			},
			ExpectTrue: true,
		}),
	)

	type testCaseGetUnhealthyHost struct {
		M3Machine         *infrav1.Metal3Machine
		Metal3Remediation *infrav1.Metal3Remediation
		ExpectPresent     bool
	}

	DescribeTable("Test GetUnhealthyHost",
		func(tc testCaseGetUnhealthyHost) {
			host := bmov1alpha1.BareMetalHost{
				ObjectMeta: testObjectMeta(baremetalhostName, namespaceName, ""),
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       metal3machineName,
						Namespace:  namespaceName,
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
			}
			fakeClient := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(&host).Build()

			remediationMgr, err := NewRemediationManager(fakeClient, nil, nil, nil, tc.M3Machine, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			result, helper, err := remediationMgr.GetUnhealthyHost(context.TODO())
			if tc.ExpectPresent {
				Expect(result).NotTo(BeNil())
				Expect(helper).NotTo(BeNil())
				Expect(err).ToNot(HaveOccurred())
			} else {
				Expect(result).To(BeNil())
				Expect(helper).To(BeNil())
				Expect(err).To(HaveOccurred())
			}
		},
		Entry("Should find the unhealthy host", testCaseGetUnhealthyHost{
			M3Machine: &infrav1.Metal3Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:            metal3machineName,
					Namespace:       namespaceName,
					OwnerReferences: []metav1.OwnerReference{},
					Annotations: map[string]string{
						HostAnnotation: namespaceName + "/" + baremetalhostName,
					},
				},
			},
			ExpectPresent: true,
		}),
		Entry("Should not find the unhealthy host", testCaseGetUnhealthyHost{
			M3Machine: &infrav1.Metal3Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:            metal3machineName,
					Namespace:       namespaceName,
					OwnerReferences: []metav1.OwnerReference{},
					Annotations: map[string]string{
						HostAnnotation: namespaceName + "/wronghostname",
					},
				},
			},
			ExpectPresent: false,
		}),
		Entry("Should not find the host, annotation is empty", testCaseGetUnhealthyHost{
			M3Machine: &infrav1.Metal3Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:            metal3machineName,
					Namespace:       namespaceName,
					OwnerReferences: []metav1.OwnerReference{},
					Annotations:     map[string]string{},
				},
			},
			ExpectPresent: false,
		}),
		Entry("Should not find the host, annotation is nil", testCaseGetUnhealthyHost{
			M3Machine: &infrav1.Metal3Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:            metal3machineName,
					Namespace:       "myns",
					OwnerReferences: []metav1.OwnerReference{},
					Annotations:     nil,
				},
			},
			ExpectPresent: false,
		}),
		Entry("Should not find the host, could not parse annotation value", testCaseGetUnhealthyHost{
			M3Machine: &infrav1.Metal3Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:            metal3machineName,
					Namespace:       "myns",
					OwnerReferences: []metav1.OwnerReference{},
					Annotations: map[string]string{
						HostAnnotation: "myns/wronghostname/wronghostname",
					},
				},
			},
			ExpectPresent: false,
		}),
		Entry("Should find host in own namespace when annotation contains a foreign namespace prefix", testCaseGetUnhealthyHost{
			M3Machine: &infrav1.Metal3Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:            metal3machineName,
					Namespace:       namespaceName,
					OwnerReferences: []metav1.OwnerReference{},
					Annotations: map[string]string{
						HostAnnotation: "other-namespace/" + baremetalhostName,
					},
				},
			},
			ExpectPresent: true,
		}),
		Entry("Should not find host in other namespace", testCaseGetUnhealthyHost{
			// The BMH is in namespaceName for all these tests.
			// We should not be able to find any BMH in the other-namespace,
			// where the M3M is located in this test.
			M3Machine: &infrav1.Metal3Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:            metal3machineName,
					Namespace:       "other-namespace",
					OwnerReferences: []metav1.OwnerReference{},
					Annotations: map[string]string{
						HostAnnotation: namespaceName + "/" + baremetalhostName,
					},
				},
			},
			ExpectPresent: false,
		}),
		Entry("Should not return a host consumed by another Metal3Machine", testCaseGetUnhealthyHost{
			// The BMH consumerRef points to metal3machineName, not to this machine.
			M3Machine: &infrav1.Metal3Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:            "another-machine",
					Namespace:       namespaceName,
					OwnerReferences: []metav1.OwnerReference{},
					Annotations: map[string]string{
						HostAnnotation: namespaceName + "/" + baremetalhostName,
					},
				},
			},
			ExpectPresent: false,
		}),
	)

	type testCaseSetAnnotation struct {
		Host       *bmov1alpha1.BareMetalHost
		M3Machine  *infrav1.Metal3Machine
		ExpectTrue bool
	}

	DescribeTable("Test SetUnhealthyAnnotation",
		func(tc testCaseSetAnnotation) {
			fakeClient := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(tc.Host).Build()
			remediationMgr, err := NewRemediationManager(fakeClient, nil, nil, nil, tc.M3Machine, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			patchError := remediationMgr.SetUnhealthyAnnotation(context.TODO())

			if tc.ExpectTrue {
				Expect(patchError).ToNot(HaveOccurred())
			} else {
				Expect(patchError).To(HaveOccurred())
			}
		},
		Entry("Should set the unhealthy annotation", testCaseSetAnnotation{
			M3Machine: &infrav1.Metal3Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:            metal3machineName,
					Namespace:       "myns",
					OwnerReferences: []metav1.OwnerReference{},
					Annotations: map[string]string{
						HostAnnotation: "myns/" + baremetalhostName,
					},
				},
			},
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Name:        baremetalhostName,
					Namespace:   "myns",
					Annotations: map[string]string{infrav1.UnhealthyAnnotation: ""},
				},
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       metal3machineName,
						Namespace:  "myns",
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
			},
			ExpectTrue: true,
		}),
		Entry("Should not set the unhealthy annotation on a host consumed by another machine", testCaseSetAnnotation{
			M3Machine: &infrav1.Metal3Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:            metal3machineName,
					Namespace:       "myns",
					OwnerReferences: []metav1.OwnerReference{},
					Annotations: map[string]string{
						HostAnnotation: "myns/" + baremetalhostName,
					},
				},
			},
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Name:      baremetalhostName,
					Namespace: "myns",
				},
				Spec: bmov1alpha1.BareMetalHostSpec{
					ConsumerRef: &corev1.ObjectReference{
						Name:       "another-machine",
						Namespace:  "myns",
						Kind:       metal3MachineKind,
						APIVersion: infrav1.GroupVersion.String(),
					},
				},
			},
			ExpectTrue: false,
		}),
		Entry("Should not set the unhealthy annotation, annotation is empty", testCaseSetAnnotation{
			M3Machine: &infrav1.Metal3Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:            metal3machineName,
					Namespace:       "myns",
					OwnerReferences: []metav1.OwnerReference{},
					Annotations:     map[string]string{},
				},
			},
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Name:        baremetalhostName,
					Namespace:   "myns",
					Annotations: map[string]string{infrav1.UnhealthyAnnotation: ""},
				},
			},
			ExpectTrue: false,
		}),
		Entry("Should not set the unhealthy annotation because of wrong HostAnnotation", testCaseSetAnnotation{
			M3Machine: &infrav1.Metal3Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:            metal3machineName,
					Namespace:       "myns",
					OwnerReferences: []metav1.OwnerReference{},
					Annotations: map[string]string{
						HostAnnotation: "myns/wronghostname",
					},
				},
			},
			Host: &bmov1alpha1.BareMetalHost{
				ObjectMeta: metav1.ObjectMeta{
					Name:        baremetalhostName,
					Namespace:   "myns",
					Annotations: map[string]string{infrav1.UnhealthyAnnotation: ""},
				},
			},
			ExpectTrue: false,
		}),
	)

	type testCaseGetRemediationType struct {
		Metal3Remediation  *infrav1.Metal3Remediation
		RemediationType    *infrav1.RemediationType
		RemediationTypeSet bool
	}

	DescribeTable("Test GetRemediationType",
		func(tc testCaseGetRemediationType) {
			remediationMgr, err := NewRemediationManager(nil, nil, nil, tc.Metal3Remediation, nil, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			remediationType := remediationMgr.GetRemediationType()
			if tc.RemediationTypeSet {
				Expect(remediationType).To(Equal(infrav1.RebootRemediationStrategy))
			} else {
				Expect(remediationType).To(Equal(infrav1.RemediationType("")))
			}
		},
		Entry("Remediation strategy type is set to Reboot, should return strategy", testCaseGetRemediationType{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Spec: infrav1.Metal3RemediationSpec{
					Strategy: &infrav1.RemediationStrategy{
						Type:       "Reboot",
						RetryLimit: 0,
					},
				},
			},
			RemediationTypeSet: true,
		}),
		Entry("Remediation strategy type is not set should return empty string", testCaseGetRemediationType{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Spec: infrav1.Metal3RemediationSpec{
					Strategy: &infrav1.RemediationStrategy{
						Type:       "",
						RetryLimit: 0,
					},
				},
			},
			RemediationTypeSet: false,
		}),
		Entry("Remediation strategy is nil should return empty string", testCaseGetRemediationType{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Spec: infrav1.Metal3RemediationSpec{},
			},
			RemediationTypeSet: false,
		}),
	)

	type testCaseGetRemediatedTime struct {
		Metal3Remediation *infrav1.Metal3Remediation
		Remediated        bool
	}

	DescribeTable("Test GetLastRemediatedTime",
		func(tc testCaseGetRemediatedTime) {
			remediationMgr, err := NewRemediationManager(nil, nil, nil, tc.Metal3Remediation, nil, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			remediationTime := remediationMgr.GetLastRemediatedTime()
			if tc.Remediated {
				Expect(remediationTime).NotTo(BeNil())
			} else {
				Expect(remediationTime).To(BeNil())
			}
		},
		Entry("Host is not yet remediated and last remediation timestamp is not set yet", testCaseGetRemediatedTime{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Status: infrav1.Metal3RemediationStatus{},
			},
			Remediated: false,
		}),
		Entry("Host is remediated and controller has set the last remediation timestamp", testCaseGetRemediatedTime{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Status: infrav1.Metal3RemediationStatus{
					LastRemediated: &metav1.Time{},
				},
			},
			Remediated: true,
		}),
	)

	type testTimeToRemediate struct {
		Metal3Remediation *infrav1.Metal3Remediation
		ExpectTrue        bool
	}

	DescribeTable("Test TimeToRemediate",
		func(tc testTimeToRemediate) {
			remediationMgr, err := NewRemediationManager(nil, nil, nil, tc.Metal3Remediation, nil, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())
			okToRemediate, nextRemediation := remediationMgr.TimeToRemediate(remediationMgr.GetTimeoutSeconds())
			if tc.ExpectTrue {
				Expect(okToRemediate).To(BeTrue())
				Expect(nextRemediation).To(Equal(time.Duration(0)))

			} else {
				Expect(okToRemediate).To(BeFalse())
				Expect(nextRemediation).NotTo(Equal(time.Duration(0)))
			}

		},
		Entry("Time to remediate reached", testTimeToRemediate{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Spec: infrav1.Metal3RemediationSpec{
					Strategy: &infrav1.RemediationStrategy{
						Type:           "",
						RetryLimit:     1,
						TimeoutSeconds: int32(600),
					},
				},
				Status: infrav1.Metal3RemediationStatus{
					Phase:          "",
					RetryCount:     1,
					LastRemediated: &metav1.Time{Time: time.Now().Add(time.Duration(-700) * time.Second)},
				},
			},
			ExpectTrue: true,
		}),
		Entry("Time to remediate is not reached because of LastRemediated is nil", testTimeToRemediate{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Spec: infrav1.Metal3RemediationSpec{
					Strategy: &infrav1.RemediationStrategy{
						Type:           "",
						RetryLimit:     1,
						TimeoutSeconds: int32(600),
					},
				},
				Status: infrav1.Metal3RemediationStatus{
					Phase:          "",
					RetryCount:     1,
					LastRemediated: nil,
				},
			},
			ExpectTrue: false,
		}),
		Entry("Time to remediate is not reached, LastRemediated + Timeout is greater than current time", testTimeToRemediate{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Spec: infrav1.Metal3RemediationSpec{
					Strategy: &infrav1.RemediationStrategy{
						Type:           "",
						RetryLimit:     1,
						TimeoutSeconds: int32(600),
					},
				},
				Status: infrav1.Metal3RemediationStatus{
					Phase:          "",
					RetryCount:     1,
					LastRemediated: &metav1.Time{Time: time.Now()},
				},
			},
			ExpectTrue: false,
		}),
	)

	type testCaseGetTimeoutSeconds struct {
		Metal3Remediation *infrav1.Metal3Remediation
		TimeoutSet        bool
	}

	DescribeTable("Test GetTimeoutSeconds",
		func(tc testCaseGetTimeoutSeconds) {
			remediationMgr, err := NewRemediationManager(nil, nil, nil, tc.Metal3Remediation, nil, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			timeoutSeconds := remediationMgr.GetTimeoutSeconds()
			if tc.TimeoutSet {
				Expect(timeoutSeconds).NotTo(BeNil())
			} else {
				Expect(timeoutSeconds).To(Equal(defaultTimeout))
			}
		},
		Entry("Timeout is not set", testCaseGetTimeoutSeconds{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Spec: infrav1.Metal3RemediationSpec{
					Strategy: &infrav1.RemediationStrategy{},
				},
			},
			TimeoutSet: false,
		}),
		Entry("Timeout is set", testCaseGetTimeoutSeconds{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Spec: infrav1.Metal3RemediationSpec{
					Strategy: &infrav1.RemediationStrategy{
						Type:           "",
						RetryLimit:     0,
						TimeoutSeconds: 300,
					},
				},
			},
			TimeoutSet: true,
		}),
	)

	DescribeTable("Test SetRemediationPhase",
		func(tc testCaseRemediationManager) {
			remediationMgr, err := NewRemediationManager(nil, nil, nil, tc.Metal3Remediation, nil, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			remediationMgr.SetRemediationPhase(infrav1.PhaseRunning)

			Expect(tc.Metal3Remediation.Status.Phase).To(Equal("Running"))
		},
		Entry("No phase", testCaseRemediationManager{
			Metal3Remediation: &infrav1.Metal3Remediation{},
		}),
		Entry("Overwride excisting phase", testCaseRemediationManager{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Status: infrav1.Metal3RemediationStatus{
					Phase: "Waiting",
				},
			},
		}),
	)

	DescribeTable("Test SetLastRemediationTime",
		func(tc testCaseRemediationManager) {
			remediationMgr, err := NewRemediationManager(nil, nil, nil, tc.Metal3Remediation, nil, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())
			now := metav1.Now()

			remediationMgr.SetLastRemediationTime(&now)

			Expect(tc.Metal3Remediation.Status.LastRemediated).ShouldNot(BeNil())
		},
		Entry("No timestamp set", testCaseRemediationManager{
			Metal3Remediation: &infrav1.Metal3Remediation{},
		}),
		Entry("Overwride excisting time", testCaseRemediationManager{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Status: infrav1.Metal3RemediationStatus{
					LastRemediated: &metav1.Time{},
				},
			},
		}),
	)

	DescribeTable("Test IncreaseRetryCount",
		func(tc testCaseRemediationManager) {
			remediationMgr, err := NewRemediationManager(nil, nil, nil, tc.Metal3Remediation, nil, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())
			oldCount := tc.Metal3Remediation.Status.RetryCount

			remediationMgr.IncreaseRetryCount()
			newCount := oldCount + 1
			Expect(tc.Metal3Remediation.Status.RetryCount).To(Equal(newCount))
		},
		Entry("RetryCount is not set", testCaseRemediationManager{
			Metal3Remediation: &infrav1.Metal3Remediation{},
		}),
		Entry("RetryCount is 0", testCaseRemediationManager{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Status: infrav1.Metal3RemediationStatus{
					RetryCount: 0,
				},
			},
		}),
		Entry("RetryCount is 2", testCaseRemediationManager{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Status: infrav1.Metal3RemediationStatus{
					RetryCount: 2,
				},
			},
		}),
	)

	type testCaseGetRemediationPhase struct {
		Metal3Remediation *infrav1.Metal3Remediation
		Succeed           bool
	}

	DescribeTable("Test GetRemediationPhase",
		func(tc testCaseGetRemediationPhase) {
			remediationMgr, err := NewRemediationManager(nil, nil, nil, tc.Metal3Remediation, nil, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			phase := remediationMgr.GetRemediationPhase()

			if tc.Succeed {
				if phase == infrav1.PhaseRunning {
					Expect(tc.Metal3Remediation.Status.Phase).Should(ContainSubstring("Running"))
				}
				if phase == infrav1.PhaseWaiting {
					Expect(tc.Metal3Remediation.Status.Phase).Should(ContainSubstring("Waiting"))
				}
				if phase == infrav1.PhaseDeleting {
					Expect(tc.Metal3Remediation.Status.Phase).Should(ContainSubstring("Deleting machine"))
				}
			} else {
				Expect(phase).ShouldNot(ContainSubstring("Deleting machine"))
				Expect(phase).ShouldNot(ContainSubstring("Waiting"))
				Expect(phase).ShouldNot(ContainSubstring("Running"))
			}

		},
		Entry("No phase set", testCaseGetRemediationPhase{
			Metal3Remediation: &infrav1.Metal3Remediation{},
			Succeed:           false,
		}),
		Entry("Phase is set to Running", testCaseGetRemediationPhase{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Status: infrav1.Metal3RemediationStatus{
					Phase: "Running",
				},
			},
			Succeed: true,
		}),
		Entry("Phase is set to Waiting", testCaseGetRemediationPhase{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Status: infrav1.Metal3RemediationStatus{
					Phase: "Waiting",
				},
			},
			Succeed: true,
		}),
		Entry("Phase is set to Deleting", testCaseGetRemediationPhase{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Status: infrav1.Metal3RemediationStatus{
					Phase: "Deleting machine",
				},
			},
			Succeed: true,
		}),
		Entry("Phase is set to something else", testCaseGetRemediationPhase{
			Metal3Remediation: &infrav1.Metal3Remediation{
				Status: infrav1.Metal3RemediationStatus{
					Phase: "test",
				},
			},
			Succeed: false,
		}),
	)

	Describe("Test PowerOffAnnotation", func() {
		bmhost := &bmov1alpha1.BareMetalHost{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "myhost",
				Namespace: namespaceName,
			},
			Spec: bmov1alpha1.BareMetalHostSpec{
				ConsumerRef: &corev1.ObjectReference{
					Name:       "mym3machine",
					Namespace:  namespaceName,
					Kind:       metal3MachineKind,
					APIVersion: infrav1.GroupVersion.String(),
				},
			},
		}

		m3machine := &infrav1.Metal3Machine{
			ObjectMeta: metav1.ObjectMeta{
				Name:            "mym3machine",
				Namespace:       namespaceName,
				OwnerReferences: []metav1.OwnerReference{},
				Annotations: map[string]string{
					HostAnnotation: namespaceName + "/myhost",
				},
			},
		}

		remediation := &infrav1.Metal3Remediation{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "myremediation",
				Namespace: namespaceName,
				UID:       "123",
			},
		}

		It("should set and remove the power off annotation as requested", func() {
			fakeClient := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(bmhost, m3machine, remediation).Build()

			remediationMgr, err := NewRemediationManager(fakeClient, nil, nil, remediation, m3machine, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			ensureNotExists := func() {
				Expect(remediationMgr.IsPowerOffRequested(context.TODO())).To(BeFalse(), "IsPowerOffrequested should return false")
				Expect(fakeClient.Get(context.TODO(), client.ObjectKeyFromObject(bmhost), bmhost)).To(Succeed())
				Expect(bmhost.ObjectMeta.Annotations).ToNot(HaveKey(remediationMgr.getPowerOffAnnotationKey()), "bmh should not have power off annotation")
			}

			ensureExists := func() {
				Expect(remediationMgr.IsPowerOffRequested(context.TODO())).To(BeTrue(), "IsPowerOffrequested should return true")
				Expect(fakeClient.Get(context.TODO(), client.ObjectKeyFromObject(bmhost), bmhost)).To(Succeed())
				Expect(bmhost.Annotations).To(HaveKeyWithValue(
					And(
						Equal(remediationMgr.getPowerOffAnnotationKey()),
						HaveSuffix(string(remediation.UID)), // to ensure that powerOffAnnotation can be formatted with the UID
					),
					ContainSubstring(string(bmov1alpha1.RebootModeHard)),
				), "bmh should have power off annotation")
			}

			ensureNotExists()

			By("Setting annotation")
			Expect(remediationMgr.SetPowerOffAnnotation(context.TODO())).To(Succeed(), "SetPowerOffAnnotation should succeed")
			ensureExists()

			By("Removing annotation")
			Expect(remediationMgr.RemovePowerOffAnnotation(context.TODO())).To(Succeed(), "RemovePowerOffAnnotation should succeed")
			ensureNotExists()
		})

		It("should not set the power off annotation on a host released by the Metal3Machine", func() {
			releasedHost := bmhost.DeepCopy()
			releasedHost.ResourceVersion = ""
			releasedHost.Spec.ConsumerRef = nil
			fakeClient := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(releasedHost, m3machine, remediation).Build()

			remediationMgr, err := NewRemediationManager(fakeClient, nil, nil, remediation, m3machine, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			// The ownership check lives in getUnhealthyHost, which SetPowerOffAnnotation
			// relies on.
			Expect(remediationMgr.SetPowerOffAnnotation(context.TODO())).To(
				MatchError(ContainSubstring("is not consumed by Metal3Machine")),
				"SetPowerOffAnnotation should refuse a host that is no longer consumed by the Metal3Machine")
			host := &bmov1alpha1.BareMetalHost{}
			Expect(fakeClient.Get(context.TODO(), client.ObjectKeyFromObject(bmhost), host)).To(Succeed())
			Expect(host.Annotations).ToNot(HaveKey(remediationMgr.getPowerOffAnnotationKey()))
		})

		It("should not set the power off annotation from a read taken before the host was released", func() {
			initialHost := bmhost.DeepCopy()
			initialHost.ResourceVersion = ""
			fakeClient := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(initialHost, m3machine, remediation).Build()

			// staleReader serves the BareMetalHost as it was before release
			// while the write goes to the real, already updated object.
			stale := &bmov1alpha1.BareMetalHost{}
			Expect(fakeClient.Get(context.TODO(), client.ObjectKeyFromObject(bmhost), stale)).To(Succeed())

			By("Releasing the host as MachineManager.Delete() does")
			released := stale.DeepCopy()
			released.Spec.ConsumerRef = nil
			Expect(fakeClient.Update(context.TODO(), released)).To(Succeed())

			staleClient := staleHostClient{Client: fakeClient, host: stale}
			remediationMgr, err := NewRemediationManager(staleClient, nil, nil, remediation, m3machine, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			err = remediationMgr.SetPowerOffAnnotation(context.TODO())
			Expect(apierrors.IsConflict(err)).To(BeTrue(), "SetPowerOffAnnotation should fail with a conflict, got %v", err)
			host := &bmov1alpha1.BareMetalHost{}
			Expect(fakeClient.Get(context.TODO(), client.ObjectKeyFromObject(bmhost), host)).To(Succeed())
			Expect(host.Annotations).ToNot(HaveKey(remediationMgr.getPowerOffAnnotationKey()))
		})
	})

	Describe("Test NodeBackupAnnotation", func() {
		It("should set and remove the node backup annotation as requested", func() {
			fakeClient := fake.NewClientBuilder().WithScheme(setupScheme()).Build()
			m3Remediation := &infrav1.Metal3Remediation{}

			remediationMgr, err := NewRemediationManager(fakeClient, nil, nil, m3Remediation, nil, nil,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			ensureNotExists := func() {
				ann, lbl := remediationMgr.GetNodeBackupAnnotations()
				Expect(ann).To(BeEmpty(), "there shouldn't be any node backup annotations")
				Expect(lbl).To(BeEmpty(), "there shouldn't be any node backup labels")
				Expect(m3Remediation.ObjectMeta.Annotations).ToNot(HaveKey(nodeAnnotationsBackupAnnotation), "bmh should not have node annotations backup annotation")
				Expect(m3Remediation.ObjectMeta.Annotations).ToNot(HaveKey(nodeLabelsBackupAnnotation), "bmh should not have node labels backup annotation")
			}

			ensureExists := func() {
				ann, lbl := remediationMgr.GetNodeBackupAnnotations()
				Expect(ann).To(Equal("foo"), "there should be node backup annotations")
				Expect(lbl).To(Equal("bar"), "there should be node backup labels")
				Expect(m3Remediation.ObjectMeta.Annotations).To(HaveKeyWithValue(
					nodeAnnotationsBackupAnnotation,
					Equal("foo"),
				), "remediation should have correct node annotations backup annotation")
				Expect(m3Remediation.ObjectMeta.Annotations).To(HaveKeyWithValue(
					nodeLabelsBackupAnnotation,
					Equal("bar"),
				), "remediation should have correct node labels backup annotation")
			}

			ensureNotExists()

			By("Setting annotations")
			Expect(remediationMgr.SetNodeBackupAnnotations("foo", "bar")).To(BeTrue(), "SetNodeBackupAnnotations should return true")
			ensureExists()

			By("Removing annotations")
			remediationMgr.RemoveNodeBackupAnnotations()
			ensureNotExists()
		})
	})

	Describe("Test Nodes", func() {
		cluster := &clusterv1.Cluster{
			ObjectMeta: metav1.ObjectMeta{
				Name: "mycluster",
			},
		}
		m3Remediation := &infrav1.Metal3Remediation{
			ObjectMeta: metav1.ObjectMeta{
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: clusterv1.GroupVersion.String(),
						Kind:       "Machine",
						Name:       "mymachine",
					},
				},
			},
		}
		capiMachine := &clusterv1.Machine{
			ObjectMeta: metav1.ObjectMeta{
				Name: "mymachine",
				Labels: map[string]string{
					"cluster.x-k8s.io/cluster-name": "mycluster",
				},
			},
			Status: clusterv1.MachineStatus{
				NodeRef: clusterv1.MachineNodeReference{
					Name: "mynode",
				},
			},
		}
		node := &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name: "mynode",
			},
		}

		It("Should find, update and delete node", func() {
			fakeClient := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(cluster, m3Remediation, capiMachine).Build()
			corev1Client := clientfake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{
				Name: node.Name,
			}}).CoreV1()
			clientGetter := func(_ context.Context, _ client.Client, _ *clusterv1.Cluster) (clientcorev1.CoreV1Interface, error) {
				return corev1Client, nil
			}
			remediationMgr, err := NewRemediationManager(fakeClient, clientGetter, nil, m3Remediation, nil, capiMachine,
				logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			By("getting cluster client")
			clusterClient, err := remediationMgr.GetClusterClient(context.TODO())
			Expect(err).ToNot(HaveOccurred(), "should get cluster client")

			By("Getting node")
			node, err := remediationMgr.GetNode(context.TODO(), clusterClient)
			Expect(err).ToNot(HaveOccurred(), "should find node without error")
			Expect(node).ToNot(BeNil(), "node should not be nil")
			Expect(node.GetName()).To(Equal("mynode"), "node should have correct name")

			By("Updating node")
			node.Annotations = make(map[string]string)
			node.Annotations["foo"] = "bar"
			Expect(remediationMgr.UpdateNode(context.TODO(), clusterClient, node)).To(Succeed(), "should update node without error")

			newNode, err := corev1Client.Nodes().Get(context.TODO(), node.Name, metav1.GetOptions{})
			Expect(err).ToNot(HaveOccurred(), "should get updated node")
			Expect(newNode.Annotations).To(HaveLen(1))
			Expect(newNode.Annotations).To(HaveKeyWithValue("foo", "bar"))

			By("Deleting node")
			Expect(remediationMgr.DeleteNode(context.TODO(), clusterClient, node)).To(Succeed(), "should delete node without error")
			_, err = corev1Client.Nodes().Get(context.TODO(), node.Name, metav1.GetOptions{})
			Expect(apierrors.IsNotFound(err)).To(BeTrue(), "expected NotFound error")
		})

	})

	Describe("Test IsNodeDrained", func() {
		It("should list pods using spec.nodeName field selector", func() {
			nodeName := "drain-node"
			clusterClientset := clientfake.NewSimpleClientset()

			usedFieldSelector := ""
			clusterClientset.Fake.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
				listAction, ok := action.(k8stesting.ListAction)
				Expect(ok).To(BeTrue())
				usedFieldSelector = listAction.GetListRestrictions().Fields.String()

				now := metav1.Now()
				return true, &corev1.PodList{Items: []corev1.Pod{{
					ObjectMeta: metav1.ObjectMeta{
						Name:              "terminating-pod",
						DeletionTimestamp: &now,
					},
					Spec: corev1.PodSpec{NodeName: nodeName},
				}}}, nil
			})

			remediationMgr, err := NewRemediationManager(nil, nil, nil,
				&infrav1.Metal3Remediation{}, nil, nil, logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			drained := remediationMgr.IsNodeDrained(context.TODO(), clusterClientset.CoreV1(),
				&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: nodeName}},
			)

			Expect(drained).To(BeFalse())
			Expect(usedFieldSelector).To(Equal("spec.nodeName=" + nodeName))
		})

		It("should use injected storage client getter and block drain on matching volume attachment", func() {
			nodeName := "mynode"
			clusterName := "mycluster"
			machineName := "mymachine"
			remediationName := "myremediation"

			workloadCluster := &clusterv1.Cluster{
				ObjectMeta: metav1.ObjectMeta{
					Name:      clusterName,
					Namespace: namespaceName,
				},
			}

			machine := &clusterv1.Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:      machineName,
					Namespace: namespaceName,
					Labels: map[string]string{
						"cluster.x-k8s.io/cluster-name": clusterName,
					},
				},
			}

			remediation := &infrav1.Metal3Remediation{
				ObjectMeta: metav1.ObjectMeta{
					Name:      remediationName,
					Namespace: namespaceName,
					OwnerReferences: []metav1.OwnerReference{{
						APIVersion: clusterv1.GroupVersion.String(),
						Kind:       "Machine",
						Name:       machineName,
					}},
				},
			}

			fakeClient := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(
				workloadCluster,
				machine,
				remediation,
			).Build()

			clusterClientset := clientfake.NewSimpleClientset(&corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "running-pod"},
				Spec:       corev1.PodSpec{NodeName: nodeName},
			})

			storageClientset := clientfake.NewSimpleClientset(&storagev1.VolumeAttachment{
				ObjectMeta: metav1.ObjectMeta{Name: "va-match"},
				Spec: storagev1.VolumeAttachmentSpec{
					Attacher: "metal3.io",
					NodeName: nodeName,
				},
			})

			storageClientGetterCalled := false
			listedVolumeAttachments := false
			storageClientset.Fake.PrependReactor("list", "volumeattachments", func(k8stesting.Action) (bool, runtime.Object, error) {
				listedVolumeAttachments = true
				return false, nil, nil
			})

			storageClientGetter := func(_ context.Context, _ client.Client, cluster *clusterv1.Cluster) (storagev1client.StorageV1Interface, error) {
				storageClientGetterCalled = true
				Expect(cluster.Name).To(Equal(clusterName))
				Expect(cluster.Namespace).To(Equal(namespaceName))
				return storageClientset.StorageV1(), nil
			}

			remediationMgr, err := NewRemediationManager(fakeClient, nil, storageClientGetter,
				remediation, nil, nil, logr.Discard(),
			)
			Expect(err).NotTo(HaveOccurred())

			drained := remediationMgr.IsNodeDrained(context.TODO(), clusterClientset.CoreV1(),
				&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: nodeName}},
			)

			Expect(storageClientGetterCalled).To(BeTrue())
			Expect(listedVolumeAttachments).To(BeTrue())
			Expect(drained).To(BeFalse())
		})
	})

	Describe("Test SetOwnerRemediatedConditionNew", func() {
		It("should hand the Machine over to its owner via v1beta1 and v1beta2 conditions", func() {
			capiMachine := &clusterv1.Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "mymachine",
					Namespace: namespaceName,
				},
				Status: clusterv1.MachineStatus{
					Conditions: []metav1.Condition{{
						Type:               clusterv1.MachineHealthCheckSucceededCondition,
						Status:             metav1.ConditionFalse,
						Reason:             clusterv1.MachineHealthCheckUnhealthyNodeReason,
						LastTransitionTime: metav1.Now(),
					}},
				},
			}
			remediation := &infrav1.Metal3Remediation{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "mymachine",
					Namespace: namespaceName,
					OwnerReferences: []metav1.OwnerReference{{
						APIVersion: clusterv1.GroupVersion.String(),
						Kind:       "Machine",
						Name:       capiMachine.Name,
					}},
				},
			}
			fakeClient := fake.NewClientBuilder().WithScheme(setupScheme()).
				WithObjects(capiMachine, remediation).
				WithStatusSubresource(&clusterv1.Machine{}).
				Build()

			remediationMgr, err := NewRemediationManager(fakeClient, nil, nil, remediation, nil, nil, logr.Discard())
			Expect(err).NotTo(HaveOccurred())
			Expect(remediationMgr.SetOwnerRemediatedConditionNew(context.TODO())).To(Succeed())

			updated := &clusterv1.Machine{}
			Expect(fakeClient.Get(context.TODO(), client.ObjectKeyFromObject(capiMachine), updated)).To(Succeed())

			Expect(deprecatedv1beta1conditions.IsFalse(updated, clusterv1.MachineOwnerRemediatedV1Beta1Condition)).To(BeTrue())
			ownerRemediated := conditions.Get(updated, clusterv1.MachineOwnerRemediatedCondition)
			Expect(ownerRemediated).NotTo(BeNil())
			Expect(ownerRemediated.Status).To(Equal(metav1.ConditionFalse))
			Expect(ownerRemediated.Reason).To(Equal(clusterv1.MachineOwnerRemediatedWaitingForRemediationReason))
			Expect(collections.IsUnhealthyAndOwnerRemediated(updated)).To(BeTrue(),
				"MachineSet and KubeadmControlPlane must select the Machine for remediation")
		})

		type ownerRemediatedCase struct {
			existingStatus        metav1.ConditionStatus
			existingV1Beta1Status corev1.ConditionStatus
			deleting              bool
			expectedStatus        metav1.ConditionStatus
			expectedReason        string
			expectedV1Beta1Status corev1.ConditionStatus
			expectedV1Beta1Reason string
		}

		DescribeTable("should not overwrite what the owner already set",
			func(tc ownerRemediatedCase) {
				capiMachine := &clusterv1.Machine{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "mymachine",
						Namespace: namespaceName,
					},
					Status: clusterv1.MachineStatus{
						Conditions: []metav1.Condition{
							{
								Type:               clusterv1.MachineHealthCheckSucceededCondition,
								Status:             metav1.ConditionFalse,
								Reason:             clusterv1.MachineHealthCheckUnhealthyNodeReason,
								LastTransitionTime: metav1.Now(),
							},
							{
								Type:               clusterv1.MachineOwnerRemediatedCondition,
								Status:             tc.existingStatus,
								Reason:             clusterv1.MachineSetMachineRemediationMachineDeletingReason,
								LastTransitionTime: metav1.Now(),
							},
						},
						Deprecated: &clusterv1.MachineDeprecatedStatus{V1Beta1: &clusterv1.MachineV1Beta1DeprecatedStatus{
							Conditions: clusterv1.Conditions{{
								Type:               clusterv1.MachineOwnerRemediatedV1Beta1Condition,
								Status:             tc.existingV1Beta1Status,
								Reason:             "OwnerReason",
								LastTransitionTime: metav1.Now(),
							}},
						}},
					},
				}
				if tc.deleting {
					capiMachine.Finalizers = []string{"test.metal3.io/keep"}
					capiMachine.DeletionTimestamp = ptr.To(metav1.Now())
				}
				remediation := &infrav1.Metal3Remediation{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "mymachine",
						Namespace: namespaceName,
						OwnerReferences: []metav1.OwnerReference{{
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "Machine",
							Name:       capiMachine.Name,
						}},
					},
				}
				fakeClient := fake.NewClientBuilder().WithScheme(setupScheme()).
					WithObjects(capiMachine, remediation).
					WithStatusSubresource(&clusterv1.Machine{}).
					Build()

				remediationMgr, err := NewRemediationManager(fakeClient, nil, nil, remediation, nil, nil, logr.Discard())
				Expect(err).NotTo(HaveOccurred())
				Expect(remediationMgr.SetOwnerRemediatedConditionNew(context.TODO())).To(Succeed())

				updated := &clusterv1.Machine{}
				Expect(fakeClient.Get(context.TODO(), client.ObjectKeyFromObject(capiMachine), updated)).To(Succeed())

				ownerRemediated := conditions.Get(updated, clusterv1.MachineOwnerRemediatedCondition)
				Expect(ownerRemediated).NotTo(BeNil())
				Expect(ownerRemediated.Status).To(Equal(tc.expectedStatus))
				Expect(ownerRemediated.Reason).To(Equal(tc.expectedReason))
				ownerRemediatedV1Beta1 := deprecatedv1beta1conditions.Get(updated, clusterv1.MachineOwnerRemediatedV1Beta1Condition)
				Expect(ownerRemediatedV1Beta1).NotTo(BeNil())
				Expect(ownerRemediatedV1Beta1.Status).To(Equal(tc.expectedV1Beta1Status))
				Expect(ownerRemediatedV1Beta1.Reason).To(Equal(tc.expectedV1Beta1Reason))
			},
			Entry("keeps conditions the owner already set to False", ownerRemediatedCase{
				existingStatus:        metav1.ConditionFalse,
				existingV1Beta1Status: corev1.ConditionFalse,
				expectedStatus:        metav1.ConditionFalse,
				expectedReason:        clusterv1.MachineSetMachineRemediationMachineDeletingReason,
				expectedV1Beta1Status: corev1.ConditionFalse,
				expectedV1Beta1Reason: "OwnerReason",
			}),
			Entry("sets a True v1beta2 condition to False like the MHC, but keeps a v1beta1 True", ownerRemediatedCase{
				existingStatus:        metav1.ConditionTrue,
				existingV1Beta1Status: corev1.ConditionTrue,
				expectedStatus:        metav1.ConditionFalse,
				expectedReason:        clusterv1.MachineOwnerRemediatedWaitingForRemediationReason,
				expectedV1Beta1Status: corev1.ConditionTrue,
				expectedV1Beta1Reason: "OwnerReason",
			}),
			Entry("does not touch a Machine that is being deleted", ownerRemediatedCase{
				existingStatus:        metav1.ConditionTrue,
				existingV1Beta1Status: corev1.ConditionTrue,
				deleting:              true,
				expectedStatus:        metav1.ConditionTrue,
				expectedReason:        clusterv1.MachineSetMachineRemediationMachineDeletingReason,
				expectedV1Beta1Status: corev1.ConditionTrue,
				expectedV1Beta1Reason: "OwnerReason",
			}),
		)
	})
})

// staleHostClient returns a fixed, possibly outdated copy of a BareMetalHost
// on Get, the way a lagging cache would, and passes everything else through.
type staleHostClient struct {
	client.Client
	host *bmov1alpha1.BareMetalHost
}

func (c staleHostClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if bmh, ok := obj.(*bmov1alpha1.BareMetalHost); ok && key == client.ObjectKeyFromObject(c.host) {
		c.host.DeepCopyInto(bmh)
		return nil
	}
	return c.Client.Get(ctx, key, obj, opts...)
}
