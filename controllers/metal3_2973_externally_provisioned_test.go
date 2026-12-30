/*
Copyright 2026 The Kubernetes Authors.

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
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	bmov1alpha1 "github.com/metal3-io/baremetal-operator/apis/metal3.io/v1alpha1"
	infrav1 "github.com/metal3-io/cluster-api-provider-metal3/api/v1beta2"
	"github.com/metal3-io/cluster-api-provider-metal3/baremetal"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/cluster-api/util/conditions"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type observedHostManager struct {
	*baremetal.MachineManager
	updated, checkedProvisioning bool
	updateErr                    error
}

func (m *observedHostManager) Update(ctx context.Context) error {
	m.updated = true
	m.updateErr = m.MachineManager.Update(ctx)
	return m.updateErr
}

func (m *observedHostManager) IsBaremetalHostProvisioned(ctx context.Context) bool {
	m.checkedProvisioning = true
	return m.MachineManager.IsBaremetalHostProvisioned(ctx)
}

func TestReconcileNormalAssociatedHost2973(t *testing.T) {
	for _, tc := range []struct {
		name       string
		external   bool
		state      bmov1alpha1.ProvisioningState
		nodeName   string
		wantReason string
	}{
		{"externally provisioned", true, bmov1alpha1.StateExternallyProvisioned, "", infrav1.CreateMachineErrorReason},
		{"external requested while still available", true, bmov1alpha1.StateAvailable, "", infrav1.CreateMachineErrorReason},
		{"leaving external", false, bmov1alpha1.StateExternallyProvisioned, "", infrav1.CreateMachineErrorReason},
		{"already provisioned with NodeRef", true, bmov1alpha1.StateExternallyProvisioned, "node-1", infrav1.UpdateMachineErrorReason},
		{"transient inspection", false, bmov1alpha1.StateInspecting, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			machine := newMachine(clusterName, machineName, metal3machineName, tc.nodeName)
			m3m := newMetal3Machine(metal3machineName, nil, nil, nil, false)
			m3m.Annotations[baremetal.HostAnnotation] = namespaceName + "/" + baremetalhostName
			m3m.Spec.Image.URL = "https://example.invalid/node.qcow2"
			m3m.Status.UserData = &corev1.SecretReference{Name: "bootstrap-data", Namespace: namespaceName}
			machine.Spec.Bootstrap.DataSecretName = &m3m.Status.UserData.Name

			if tc.nodeName != "" {
				m3m.Spec.ProviderID = "metal3://" + tc.nodeName
				m3m.Status.Initialization.Provisioned = new(true)
				conditions.Set(m3m, metav1.Condition{
					Type:   infrav1.AssociateBareMetalHostCondition,
					Status: metav1.ConditionTrue,
					Reason: infrav1.AssociateBareMetalHostSuccessReason,
				})
			}
			host := newBareMetalHost(baremetalhostName, nil, nil, nil, false)
			host.Spec.ConsumerRef = &corev1.ObjectReference{
				APIVersion: m3m.APIVersion, Kind: m3m.Kind, Namespace: m3m.Namespace, Name: m3m.Name,
			}
			host.Spec.ExternallyProvisioned = tc.external
			host.Status.Provisioning.State = tc.state
			before := host.DeepCopy()
			c := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(machine, m3m, host).Build()
			manager, err := baremetal.NewMachineManager(c, nil, nil, machine, m3m, logr.Discard())
			if err != nil {
				t.Fatal(err)
			}
			m := &observedHostManager{MachineManager: manager}
			r := &Metal3MachineReconciler{Client: c}
			result, reconcileErr := r.reconcileNormal(ctx, m, logr.Discard(), namespaceName, clusterName, time.Now())
			saved := &bmov1alpha1.BareMetalHost{}
			if err := c.Get(ctx, client.ObjectKeyFromObject(before), saved); err != nil {
				t.Fatal(err)
			}
			t.Logf("Update called=%t err=%v, checked provisioning=%t, result=%+v err=%v",
				m.updated, m.updateErr, m.checkedProvisioning, result, reconcileErr)
			t.Logf("persisted BMH imageSet=%t userDataSet=%t online=%t",
				saved.Spec.Image != nil, saved.Spec.UserData != nil, saved.Spec.Online)
			for _, condition := range m3m.GetConditions() {
				t.Logf("%s=%s reason=%s message=%q", condition.Type, condition.Status, condition.Reason, condition.Message)
			}
			if !m.updated {
				t.Fatal("reconcileNormal returned before MachineManager.Update")
			}
			if !equality.Semantic.DeepEqual(before.Spec.ConsumerRef, saved.Spec.ConsumerRef) {
				t.Error("changed the existing consumer reference")
			}
			if !conditions.IsTrue(m3m, infrav1.AssociateBareMetalHostCondition) {
				t.Error("the existing BareMetalHost association should remain true")
			}
			metadata := conditions.Get(m3m, infrav1.AssociateMetal3MachineMetaDataCondition)
			if tc.wantReason != "" {
				if !equality.Semantic.DeepEqual(before.Spec, saved.Spec) {
					t.Error("modified the spec of an externally managed host")
				}
				if reconcileErr != nil || m.updateErr == nil || m.checkedProvisioning || result.RequeueAfter != 30*time.Second {
					t.Errorf("expected a delayed retry after Update, got result=%+v err=%v", result, reconcileErr)
				}
				if metadata == nil || metadata.Status != metav1.ConditionFalse || metadata.Reason != tc.wantReason ||
					!strings.Contains(metadata.Message, host.Name) || !strings.Contains(metadata.Message, "externally provisioned") {
					t.Errorf("expected a host-specific conflict with reason %s, got %+v", tc.wantReason, metadata)
				}
				return
			}
			if m.updateErr != nil || reconcileErr != nil || !m.checkedProvisioning || result.RequeueAfter != 0 ||
				metadata == nil || metadata.Status != metav1.ConditionTrue {
				t.Error("expected inspection to reach the normal provisioning wait without an error")
			}
		})
	}
}
