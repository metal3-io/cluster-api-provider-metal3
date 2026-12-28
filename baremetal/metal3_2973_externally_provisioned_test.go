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

package baremetal

import (
	"errors"
	"testing"

	"github.com/go-logr/logr"
	bmov1alpha1 "github.com/metal3-io/baremetal-operator/apis/metal3.io/v1alpha1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestAssociatedHostUpdate2973(t *testing.T) {
	for _, tc := range []struct {
		name     string
		state    bmov1alpha1.ProvisioningState
		external bool
	}{
		{"available", bmov1alpha1.StateAvailable, false},
		{"inspecting", bmov1alpha1.StateInspecting, false},
		{"entering_external", bmov1alpha1.StateAvailable, true},
		{"external", bmov1alpha1.StateExternallyProvisioned, true},
		{"leaving_external", bmov1alpha1.StateExternallyProvisioned, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			machine := newMachine(machineName, nil)
			m3 := newMetal3Machine(metal3machineName, m3mSpecAll(), m3mSecretStatus(),
				m3mObjectMetaWithValidAnnotations())
			machine.Spec.Bootstrap.DataSecretName = &m3.Status.UserData.Name
			spec := bmhSpecNoImg()
			spec.ExternallyProvisioned = tc.external
			host := newBareMetalHost(baremetalhostName, spec, tc.state, bmhStatus(),
				true, "metadata", false, "", false)
			c := fake.NewClientBuilder().WithScheme(setupSchemeMm()).
				WithObjects(host, m3, machine).Build()
			mgr, err := NewMachineManager(c, nil, nil, machine, m3, logr.Discard())
			if err != nil {
				t.Fatal(err)
			}
			if !mgr.HasAnnotation() || !mgr.IsBootstrapReady() || mgr.IsProvisioned() {
				t.Fatal("expected an associated, bootstrap-ready machine awaiting provisioning")
			}
			key := client.ObjectKeyFromObject(host)
			readHost := func() *bmov1alpha1.BareMetalHost {
				t.Helper()
				h := &bmov1alpha1.BareMetalHost{}
				if err := c.Get(ctx, key, h); err != nil {
					t.Fatal(err)
				}
				return h
			}
			before := readHost()
			if before.Status.Provisioning.State != tc.state || before.Spec.ExternallyProvisioned != tc.external ||
				!equality.Semantic.DeepEqual(before.Spec.ConsumerRef, consumerRef()) || before.Spec.Online || before.Spec.Image != nil || before.Spec.UserData != nil {
				t.Fatal("unexpected initial host state")
			}

			updateErr := mgr.Update(ctx)
			after := readHost()
			t.Logf("state=%q external=%t err=%v image=%t userData=%t metaData=%t networkData=%t online=%t provisioned=%t",
				tc.state, tc.external, updateErr, after.Spec.Image != nil, after.Spec.UserData != nil,
				after.Spec.MetaData != nil, after.Spec.NetworkData != nil, after.Spec.Online, mgr.IsBaremetalHostProvisioned(ctx))
			if !equality.Semantic.DeepEqual(before.Spec.ConsumerRef, after.Spec.ConsumerRef) {
				t.Error("the associated consumer changed")
			}
			if tc.external || tc.state == bmov1alpha1.StateExternallyProvisioned {
				if !equality.Semantic.DeepEqual(before.Spec, after.Spec) {
					t.Error("CAPM3 modified the spec of an externally managed host")
				}
				var retry ReconcileError
				if !errors.As(updateErr, &retry) || !retry.IsTransient() || retry.GetRequeueAfter() != requeueAfter {
					t.Errorf("expected a transient error with a %s delay, got %v", requeueAfter, updateErr)
				}
				return
			}
			if updateErr != nil {
				t.Fatalf("unexpected update error: %v", updateErr)
			}
			if tc.state == bmov1alpha1.StateAvailable &&
				(after.Spec.Image == nil || after.Spec.Image.URL != m3.Spec.Image.URL ||
					!equality.Semantic.DeepEqual(after.Spec.UserData, m3.Status.UserData) || !after.Spec.Online) {
				t.Error("positive control did not apply the requested host configuration")
			}
		})
	}
}

func TestHostSelection2973(t *testing.T) {
	for _, existing := range []bool{false, true} {
		name := "unclaimed"
		if existing {
			name = "recovering_consumer_ref"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			machine := newMachine(machineName, nil)
			m3 := newMetal3Machine(metal3machineName, m3mSpecAll(), m3mSecretStatus(), m3mObjectMetaWithValidAnnotations())
			delete(m3.Annotations, HostAnnotation)
			machine.Spec.Bootstrap.DataSecretName = &m3.Status.UserData.Name
			spec := bmhSpecNoImg()
			spec.ExternallyProvisioned = true
			if !existing {
				spec.ConsumerRef = nil
			}
			h := newBareMetalHost(baremetalhostName, spec, bmov1alpha1.StateAvailable, bmhStatus(),
				true, "metadata", false, "", false)
			before := h.DeepCopy()
			c := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(h, m3, machine).Build()
			mgr, err := NewMachineManager(c, nil, nil, machine, m3, logr.Discard())
			if err != nil {
				t.Fatal(err)
			}
			reason, assocErr := mgr.Associate(ctx)
			saved := &bmov1alpha1.BareMetalHost{}
			if err := c.Get(ctx, client.ObjectKeyFromObject(h), saved); err != nil {
				t.Fatal(err)
			}
			t.Logf("existing consumer=%t reason=%q err=%v associated=%t image=%t online=%t",
				existing, reason, assocErr, mgr.HasAnnotation(), saved.Spec.Image != nil, saved.Spec.Online)
			if !equality.Semantic.DeepEqual(before.Spec, saved.Spec) || mgr.HasAnnotation() {
				t.Error("Associate claimed or modified the externally managed host")
			}
			var retry ReconcileError
			if !errors.As(assocErr, &retry) || !retry.IsTransient() || retry.GetRequeueAfter() != requeueAfter {
				t.Errorf("expected a transient association error with a %s delay, got %v", requeueAfter, assocErr)
			}
		})
	}
}

func TestExternalProvisioningNodeReuse2973(t *testing.T) {
	for _, tc := range []struct {
		name     string
		label    string
		state    bmov1alpha1.ProvisioningState
		external bool
		wantHost string
	}{
		{"entering", "cp-test1", bmov1alpha1.StateAvailable, true, ""},
		{"external", "cp-test1", bmov1alpha1.StateExternallyProvisioned, true, ""},
		{"leaving", "cp-test1", bmov1alpha1.StateExternallyProvisioned, false, ""},
		{"available_again", "cp-test1", bmov1alpha1.StateAvailable, false, "reserved"},
		{"unrelated_reservation", "cp-other", bmov1alpha1.StateAvailable, true, "spare"},
		{"unreserved_external", "", bmov1alpha1.StateAvailable, true, "spare"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			machine := newMachine(machineName, nil)
			machine.Labels = map[string]string{clusterv1.MachineControlPlaneLabel: ""}
			machine.OwnerReferences = []metav1.OwnerReference{{
				APIVersion: "controlplane.cluster.x-k8s.io/v1beta2", Kind: "KubeadmControlPlane", Name: "test1",
			}}
			m3 := newMetal3Machine(metal3machineName, m3mSpecAll(), m3mSecretStatus(), m3mObjectMetaWithValidAnnotations())
			delete(m3.Annotations, HostAnnotation)
			machine.Spec.Bootstrap.DataSecretName = &m3.Status.UserData.Name
			reserved := newBareMetalHost("reserved", &bmov1alpha1.BareMetalHostSpec{
				ExternallyProvisioned: tc.external,
			}, tc.state, bmhStatus(), false, "metadata", false, "", false)
			if tc.label != "" {
				reserved.Labels = map[string]string{nodeReuseLabelName: tc.label}
			}
			spare := newBareMetalHost("spare", &bmov1alpha1.BareMetalHostSpec{}, bmov1alpha1.StateAvailable,
				bmhStatus(), false, "metadata", false, "", false)
			spare.UID = "spare-uid"
			c := fake.NewClientBuilder().WithScheme(setupSchemeMm()).WithObjects(machine, m3, reserved, spare).Build()
			mgr, err := NewMachineManager(c, nil, nil, machine, m3, logr.Discard())
			if err != nil {
				t.Fatal(err)
			}
			_, assocErr := mgr.Associate(ctx)
			t.Logf("association=%q err=%v", m3.Annotations[HostAnnotation], assocErr)
			if tc.wantHost == "" {
				var retry ReconcileError
				if !errors.As(assocErr, &retry) || !retry.IsTransient() || retry.GetRequeueAfter() != requeueAfter || mgr.HasAnnotation() {
					t.Errorf("expected a retry without claiming the spare host, got %q, err=%v", m3.Annotations[HostAnnotation], assocErr)
				}
			} else if assocErr != nil || m3.Annotations[HostAnnotation] != namespaceName+"/"+tc.wantHost {
				t.Errorf("expected to associate %s, got %q, err=%v", tc.wantHost, m3.Annotations[HostAnnotation], assocErr)
			}
			for _, h := range []*bmov1alpha1.BareMetalHost{reserved, spare} {
				saved := &bmov1alpha1.BareMetalHost{}
				if err := c.Get(ctx, client.ObjectKeyFromObject(h), saved); err != nil {
					t.Fatal(err)
				}
				if h.Name == tc.wantHost {
					if !equality.Semantic.DeepEqual(saved.Spec.ConsumerRef, consumerRef()) {
						t.Errorf("wrong consumer for %s", h.Name)
					}
				} else if !equality.Semantic.DeepEqual(h.Spec, saved.Spec) || !equality.Semantic.DeepEqual(h.Labels, saved.Labels) {
					t.Errorf("unexpected write to %s", h.Name)
				}
			}
		})
	}
}
