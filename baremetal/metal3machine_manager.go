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
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	bmov1alpha1 "github.com/metal3-io/baremetal-operator/apis/metal3.io/v1alpha1"
	infrav1 "github.com/metal3-io/cluster-api-provider-metal3/api/v1beta2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/strategicpatch"
	clientcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/tools/cache"
	"k8s.io/utils/ptr"
	controlplanev1 "sigs.k8s.io/cluster-api/api/controlplane/kubeadm/v1beta2"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	capierrors "sigs.k8s.io/cluster-api/api/deprecated/errors"
	"sigs.k8s.io/cluster-api/util"
	"sigs.k8s.io/cluster-api/util/conditions"
	deprecatedv1beta1conditions "sigs.k8s.io/cluster-api/util/conditions/deprecated/v1beta1"
	"sigs.k8s.io/cluster-api/util/patch"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/yaml"
)

const (
	// ProviderName is exported.
	ProviderName = "metal3"
	// HostAnnotation is the key for an annotation that should go on a Metal3Machine to
	// reference what BareMetalHost it corresponds to.
	HostAnnotation = "metal3.io/BareMetalHost"
	// nodeReuseLabelName is the label set on BMH when node reuse feature is enabled.
	nodeReuseLabelName = "infrastructure.cluster.x-k8s.io/node-reuse"
	requeueAfter       = time.Second * 30
	bmRoleControlPlane = "control-plane"
	bmRoleNode         = "node"
	// PausedAnnotationKey is an annotation to be used for pausing a BMH.
	PausedAnnotationKey = "metal3.io/capm3"
	// BlockMoveAnnotation is the clusterctl annotation that prevents an object
	// from being moved until it is removed. Used to synchronize pause/status
	// annotation application with clusterctl pivot operations.
	BlockMoveAnnotation = "clusterctl.cluster.x-k8s.io/block-move"
	// ProviderIDPrefix is a prefix for ProviderID.
	ProviderIDPrefix = "metal3://"
	// ProviderLabelPrefix is a label prefix for ProviderID.
	ProviderLabelPrefix = "metal3.io/uuid"
	// FailureDomainLabelName is a label name for FailureDomains.
	FailureDomainLabelName = "infrastructure.cluster.x-k8s.io/failure-domain"
	// MetaDataInternalIPKey is the optional, case-sensitive key in the metaData
	// secret whose value overrides the InternalIP address of the Machine.
	MetaDataInternalIPKey = "InternalIP"
	// MetaDataExternalIPKey is the optional, case-sensitive key in the metaData
	// secret whose value overrides the ExternalIP address of the Machine.
	MetaDataExternalIPKey = "ExternalIP"
)

var (
	// EnableFailureDomainFallback controls what pickHost does when the
	// Metal3Machine has a failure domain assigned but no available host
	// carries a matching failure-domain label. When true (the default for
	// now) any available host is chosen, preserving the historical behavior.
	// When false the machine is left unassociated and keeps requeueing until
	// a host in its failure domain becomes available, which is the behavior
	// required by the Cluster API InfraMachine contract.
	//
	// This flag is transitional: the default changes to false in the next
	// release and the flag is removed afterwards.
	EnableFailureDomainFallback = true

	// ErrNoAvailableHostInFailureDomain is returned (wrapped in a transient
	// ReconcileError) when the Metal3Machine has a failure domain assigned,
	// EnableFailureDomainFallback is false and no available host carries a
	// matching failure-domain label. Callers use errors.Is to surface the
	// wait on the Metal3Machine.
	ErrNoAvailableHostInFailureDomain = errors.New("no available host in failure domain")
)

var (
	// Capm3FastTrack is the variable fetched from the CAPM3_FAST_TRACK environment variable.
	Capm3FastTrack    = os.Getenv("CAPM3_FAST_TRACK")
	associateBMHMutex sync.Mutex
)

// MachineManagerInterface is an interface for a MachineManager.
type MachineManagerInterface interface {
	SetFinalizer()
	UnsetFinalizer()
	IsProvisioned() bool
	IsBaremetalHostProvisioned(context.Context) bool
	IsBootstrapReady() bool
	MachineHasNodeRef() bool
	Associate(context.Context) (string, error)
	ConvertOwnerRefToConsumerRef(context.Context) error
	SetFailureDomainMapped(bool)
	Delete(context.Context) error
	Update(context.Context) error
	HasAnnotation() bool
	SetProviderID(string)
	SetDefaultProviderID() error
	SetProviderIDFromCloudProviderNode(context.Context, ClientGetter) error
	SetProviderIDFromNodeLabel(context.Context, ClientGetter) (bool, error)
	SetNodeProviderIDByHostname(context.Context, ClientGetter) error
	NodeWithMatchingProviderIDExists(context.Context, ClientGetter) bool
	Metal3MachineHasProviderID() bool
	SetPauseAnnotation(context.Context) error
	RemovePauseAnnotation(context.Context) error
	EnsureBlockMoveAnnotation(context.Context) error
	DissociateM3Metadata(context.Context) error
	AssociateM3Metadata(context.Context) error
	SetError(string, capierrors.MachineStatusError)
	SetV1Beta1ConditionToFalse(clusterv1.ConditionType, string, clusterv1.ConditionSeverity, string, ...any)
	SetV1Beta1ConditionToTrue(clusterv1.ConditionType)
	SetCondition(string, metav1.ConditionStatus, string, string)
	CloudProviderEnabled() bool
	SetReadyTrue()
	GetMetal3Machine() *infrav1.Metal3Machine
	SetMetal3DataReadyConditionTrue(reason string)
}

// MachineManager is responsible for performing machine reconciliation.
type MachineManager struct {
	client client.Client

	Cluster               *clusterv1.Cluster
	Metal3Cluster         *infrav1.Metal3Cluster
	MachineList           *clusterv1.MachineList
	Machine               *clusterv1.Machine
	Metal3Machine         *infrav1.Metal3Machine
	Metal3MachineTemplate *infrav1.Metal3MachineTemplate
	MachineSet            *clusterv1.MachineSet
	MachineSetList        *clusterv1.MachineSetList
	Log                   logr.Logger

	// failureDomainMapped is set by the controller when the Metal3Machine
	// received the dataTemplate mapped to its assigned failure domain. Such a
	// machine must never fall back to a host in another failure domain, so
	// host selection treats it as if EnableFailureDomainFallback were false.
	// It is recomputed on every reconcile and never persisted.
	failureDomainMapped bool
}

// GetMetal3Machine returns the underlying Metal3Machine object.
func (m *MachineManager) GetMetal3Machine() *infrav1.Metal3Machine {
	return m.Metal3Machine
}

// NewMachineManager returns a new helper for managing a machine.
func NewMachineManager(client client.Client,
	cluster *clusterv1.Cluster, metal3Cluster *infrav1.Metal3Cluster,
	machine *clusterv1.Machine, metal3machine *infrav1.Metal3Machine,
	machineLog logr.Logger) (*MachineManager, error) {
	return &MachineManager{
		client: client,

		Cluster:       cluster,
		Metal3Cluster: metal3Cluster,
		Machine:       machine,
		Metal3Machine: metal3machine,
		Log:           machineLog,
	}, nil
}

// NewMachineSetManager returns a new helper for managing a machineset.
func NewMachineSetManager(client client.Client,
	machine *clusterv1.Machine, machineSetList *clusterv1.MachineSetList,
	machineLog logr.Logger) (*MachineManager, error) {
	return &MachineManager{
		client:         client,
		Machine:        machine,
		MachineSetList: machineSetList,
		Log:            machineLog,
	}, nil
}

// SetFinalizer sets finalizer.
func (m *MachineManager) SetFinalizer() {
	// If the Metal3Machine doesn't have finalizer, add it.
	if !controllerutil.ContainsFinalizer(m.Metal3Machine, infrav1.MachineFinalizer) {
		m.Log.V(VerbosityLevelTrace).Info("Adding finalizer to Metal3Machine")
		controllerutil.AddFinalizer(m.Metal3Machine, infrav1.MachineFinalizer)
	}
}

// UnsetFinalizer unsets finalizer.
func (m *MachineManager) UnsetFinalizer() {
	// Cluster is deleted so remove the finalizer.
	m.Log.V(VerbosityLevelTrace).Info("Removing finalizer from Metal3Machine")
	controllerutil.RemoveFinalizer(m.Metal3Machine, infrav1.MachineFinalizer)
}

// IsProvisioned checks if the metal3machine is provisioned.
func (m *MachineManager) IsProvisioned() bool {
	if m.Metal3Machine.Spec.ProviderID != "" && ptr.Deref(m.Metal3Machine.Status.Initialization.Provisioned, false) {
		m.Log.V(VerbosityLevelTrace).Info("Metal3Machine is provisioned",
			LogFieldMetal3Machine, m.Metal3Machine.Name,
			LogFieldProviderID, m.Metal3Machine.Spec.ProviderID)
		return true
	}
	m.Log.V(VerbosityLevelTrace).Info("Metal3Machine is not provisioned",
		LogFieldMetal3Machine, m.Metal3Machine.Name)
	return false
}

// IsBaremetalHostProvisioned returns true if the provisioning state of the underlying baremetalhost is `Provisioned`.
func (m *MachineManager) IsBaremetalHostProvisioned(ctx context.Context) bool {
	m.Log.V(VerbosityLevelDebug).Info("Checking if BareMetalHost is provisioned",
		LogFieldMetal3Machine, m.Metal3Machine.Name,
		LogFieldNamespace, m.Metal3Machine.Namespace)
	host, err := getHost(ctx, m.Metal3Machine, m.client, m.Log)
	if err != nil {
		m.Log.V(VerbosityLevelDebug).Info("Failed to get BareMetalHost",
			LogFieldMetal3Machine, m.Metal3Machine.Name,
			LogFieldError, err.Error())
		return false
	}
	if host == nil {
		m.Log.V(VerbosityLevelDebug).Info("BareMetalHost not found for Metal3Machine",
			LogFieldMetal3Machine, m.Metal3Machine.Name,
			LogFieldNamespace, m.Metal3Machine.Namespace)
		return false
	}
	return host.Status.Provisioning.State == bmov1alpha1.StateProvisioned
}

// IsBootstrapReady checks if the machine is given Bootstrap data.
func (m *MachineManager) IsBootstrapReady() bool {
	if m.Machine.Spec.Bootstrap.ConfigRef.IsDefined() {
		bootstrapReadyCondition := deprecatedv1beta1conditions.Get(m.Machine, clusterv1.BootstrapReadyV1Beta1Condition)
		if bootstrapReadyCondition == nil {
			return false
		}
		return bootstrapReadyCondition.Status == corev1.ConditionTrue
	}
	return m.Machine.Spec.Bootstrap.DataSecretName != nil
}

func (m *MachineManager) MachineHasNodeRef() bool {
	return m.Machine.Status.NodeRef.IsDefined()
}

// isControlPlane returns true if the machine is a control plane.
func (m *MachineManager) isControlPlane() bool {
	return util.IsControlPlaneMachine(m.Machine)
}

// role returns the machine role from the labels.
func (m *MachineManager) role() string {
	if util.IsControlPlaneMachine(m.Machine) {
		return bmRoleControlPlane
	}
	return bmRoleNode
}

// EnsureBlockMoveAnnotation ensures the block-move annotation is present on
// the associated BareMetalHost to prevent clusterctl from moving it while the
// BareMetalHost is not paused.
// The annotation is NOT re-set if the BMH already has a pause annotation.
func (m *MachineManager) EnsureBlockMoveAnnotation(ctx context.Context) error {
	host, helper, err := m.getHost(ctx)
	if err != nil {
		return err
	}
	if host == nil {
		return nil
	}
	// Only set on BMH that are associated with a Metal3Machine (have a consumer)
	if host.Spec.ConsumerRef == nil || !consumerRefMatches(host.Spec.ConsumerRef, m.Metal3Machine) {
		return nil
	}

	annotations := host.GetAnnotations()
	if annotations == nil {
		annotations = make(map[string]string)
	}

	if _, exists := annotations[BlockMoveAnnotation]; exists {
		return nil // Already present
	}

	// Don't re-set block-move if BMH is already paused — SetPauseAnnotation()
	// already completed its lifecycle and intentionally removed block-move.
	if _, paused := annotations[bmov1alpha1.PausedAnnotation]; paused {
		return nil
	}

	m.Log.Info("Ensuring block-move annotation on BareMetalHost",
		LogFieldHost, host.Name,
		LogFieldNamespace, host.Namespace)
	annotations[BlockMoveAnnotation] = ""
	host.SetAnnotations(annotations)
	return helper.Patch(ctx, host)
}

// RemovePauseAnnotation checks and/or Removes the pause annotations on associated bmh.
func (m *MachineManager) RemovePauseAnnotation(ctx context.Context) error {
	m.Log.V(VerbosityLevelTrace).Info("Checking for pause annotation removal")
	// look for associated BMH
	host, err := getHost(ctx, m.Metal3Machine, m.client, m.Log)
	if err != nil {
		m.Log.Info("Failed to get BareMetalHost for Metal3Machine, requeuing",
			LogFieldMetal3Machine, m.Metal3Machine.Name,
			LogFieldNamespace, m.Metal3Machine.Namespace,
			LogFieldError, err.Error())
		return WithTransientError(errors.New("failed to get a BareMetalHost for the Metal3Machine, requeuing"), requeueAfter)
	}

	// The machine's host annotation may be stale; only modify a host it owns.
	if host == nil || host.Spec.ConsumerRef == nil || !consumerRefMatches(host.Spec.ConsumerRef, m.Metal3Machine) {
		return nil
	}

	hostBefore := host.DeepCopy()
	annotations := host.GetAnnotations()

	if annotations != nil {
		if _, ok := annotations[bmov1alpha1.PausedAnnotation]; ok {
			if m.Cluster.Name == host.Labels[clusterv1.ClusterNameLabel] && annotations[bmov1alpha1.PausedAnnotation] == PausedAnnotationKey {
				// Removing BMH Paused Annotation Since Owner Cluster is not paused.
				delete(host.Annotations, bmov1alpha1.PausedAnnotation)
				return m.patchHost(ctx, host, hostBefore)
			} else if m.Cluster.Name == host.Labels[clusterv1.ClusterNameLabel] && annotations[bmov1alpha1.PausedAnnotation] != PausedAnnotationKey {
				m.Log.Info("BareMetalHost is paused by user, not removing pause annotation",
					LogFieldHost, host.Name,
					LogFieldNamespace, host.Namespace,
					LogFieldCluster, m.Cluster.Name)
				return nil
			}
		}
	}
	return nil
}

// SetPauseAnnotation sets the pause annotations on associated bmh.
func (m *MachineManager) SetPauseAnnotation(ctx context.Context) error {
	m.Log.V(VerbosityLevelTrace).Info("Setting pause annotation on BareMetalHost")
	// look for associated BMH
	host, err := getHost(ctx, m.Metal3Machine, m.client, m.Log)
	if err != nil {
		m.Log.Info("Failed to get BareMetalHost for Metal3Machine, requeuing",
			LogFieldMetal3Machine, m.Metal3Machine.Name,
			LogFieldNamespace, m.Metal3Machine.Namespace,
			LogFieldError, err.Error())
		return WithTransientError(fmt.Errorf("failed to get the BareMetalHost associated with Metal3Machine %s, requeuing", m.Metal3Machine.Name), requeueAfter)
	}
	// The machine's host annotation may be stale; only modify a host it owns.
	if host == nil || host.Spec.ConsumerRef == nil || !consumerRefMatches(host.Spec.ConsumerRef, m.Metal3Machine) {
		return nil
	}

	hostBefore := host.DeepCopy()
	annotations := host.GetAnnotations()

	if annotations != nil {
		if _, ok := annotations[bmov1alpha1.PausedAnnotation]; ok {
			// BMH is already paused. Clean up block-move annotation if present.
			if _, hasBlockMove := annotations[BlockMoveAnnotation]; hasBlockMove {
				m.Log.Info("Removing stale block-move annotation from paused BMH",
					LogFieldHost, host.Name,
					LogFieldNamespace, host.Namespace)
				delete(host.Annotations, BlockMoveAnnotation)
				if patchErr := m.patchHost(ctx, host, hostBefore); patchErr != nil {
					return fmt.Errorf("failed to remove stale block-move annotation: %w", patchErr)
				}
			}
			m.Log.Info("BareMetalHost is already paused",
				LogFieldHost, host.Name,
				LogFieldNamespace, host.Namespace)
			return nil
		}
	} else {
		host.Annotations = make(map[string]string)
	}

	// Ensure block-move annotation is present to prevent clusterctl
	// from moving the BMH before pause and status annotations are set.
	if _, hasBlockMove := host.Annotations[BlockMoveAnnotation]; !hasBlockMove {
		m.Log.Info("Setting block-move annotation on BareMetalHost",
			LogFieldHost, host.Name,
			LogFieldNamespace, host.Namespace)
		host.Annotations[BlockMoveAnnotation] = ""
		if patchErr := m.patchHost(ctx, host, hostBefore); patchErr != nil {
			return fmt.Errorf("failed to set block-move annotation: %w", patchErr)
		}
		hostBefore = host.DeepCopy()
	}

	// Set pause and status annotations
	m.Log.Info("Adding pause annotation to BareMetalHost",
		LogFieldHost, host.Name,
		LogFieldNamespace, host.Namespace)
	host.Annotations[bmov1alpha1.PausedAnnotation] = PausedAnnotationKey

	// Setting annotation with BMH status
	newAnnotation, err := json.Marshal(&host.Status)
	if err != nil {
		m.SetError("Failed to marshal the BareMetalHost status",
			capierrors.UpdateMachineError,
		)
		return fmt.Errorf("failed to marshal status annotation: %w", err)
	}
	obj := map[string]any{}
	if err = json.Unmarshal(newAnnotation, &obj); err != nil {
		return fmt.Errorf("failed to unmarshal status annotation: %w", err)
	}
	delete(obj, "hardware")
	newAnnotation, err = json.Marshal(obj)
	if err != nil {
		m.SetError("Failed to marshal the BareMetalHost status",
			capierrors.UpdateMachineError,
		)
		return fmt.Errorf("failed to marshal status annotation: %w", err)
	}
	host.Annotations[bmov1alpha1.StatusAnnotation] = string(newAnnotation)

	if patchErr := m.patchHost(ctx, host, hostBefore); patchErr != nil {
		return fmt.Errorf("failed to set pause annotations: %w", patchErr)
	}

	hostBefore = host.DeepCopy()

	if _, hasBlockMove := host.Annotations[BlockMoveAnnotation]; hasBlockMove {
		m.Log.Info("Removing block-move annotation from BareMetalHost",
			LogFieldHost, host.Name,
			LogFieldNamespace, host.Namespace)
		delete(host.Annotations, BlockMoveAnnotation)
		if patchErr := m.patchHost(ctx, host, hostBefore); patchErr != nil {
			return fmt.Errorf("failed to remove block-move annotation: %w", patchErr)
		}
	}

	return nil
}

// SetFailureDomainMapped records whether the machine received the
// dataTemplate mapped to its assigned failure domain. See failureDomainMapped.
func (m *MachineManager) SetFailureDomainMapped(mapped bool) {
	m.failureDomainMapped = mapped
}

// mustStayInFailureDomain reports whether host selection has to wait for a
// host in the machine's failure domain instead of falling back to any host.
func (m *MachineManager) mustStayInFailureDomain() bool {
	return !EnableFailureDomainFallback || m.failureDomainMapped
}

func externallyProvisioned(host *bmov1alpha1.BareMetalHost) bool {
	return host.Spec.ExternallyProvisioned || host.Status.Provisioning.State == bmov1alpha1.StateExternallyProvisioned
}

func externallyProvisionedError(host *bmov1alpha1.BareMetalHost) error {
	return WithTransientError(fmt.Errorf("BareMetalHost %s/%s is externally provisioned", host.Namespace, host.Name), requeueAfter)
}

// Associate associates a machine and is invoked by the Machine Controller.
func (m *MachineManager) Associate(ctx context.Context) (string, error) {
	// Parallel attempts to associate is problematic since the same BMH
	// could be selected for multiple M3Ms. Therefore we use a mutex lock here.
	associateBMHMutex.Lock()
	defer associateBMHMutex.Unlock()
	m.Log.Info("Associating Metal3Machine with BareMetalHost",
		LogFieldMachine, m.Machine.Name,
		LogFieldMetal3Machine, m.Metal3Machine.Name,
		LogFieldNamespace, m.Metal3Machine.Namespace)

	// load and validate the config
	if m.Metal3Machine == nil {
		// Should have been picked earlier. Do not requeue
		return "", nil
	}

	// look for associated BMH
	host, err := getHost(ctx, m.Metal3Machine, m.client, m.Log)
	if err != nil {
		return "", err
	}

	// no BMH found, trying to choose from available ones
	chosenHostReason := infrav1.AssociateBareMetalHostSuccessReason
	if host == nil {
		host, chosenHostReason, err = m.chooseHost(ctx)
		if err != nil {
			return "", err
		}
		if host == nil {
			if m.mustStayInFailureDomain() && m.Metal3Machine.Spec.FailureDomain != "" {
				m.Log.Info("No available BareMetalHost in the assigned failure domain and fallback is not allowed, requeuing",
					LogFieldMetal3Machine, m.Metal3Machine.Name,
					LogFieldNamespace, m.Metal3Machine.Namespace,
					LogFieldFailureDomain, m.Metal3Machine.Spec.FailureDomain)
				return "", WithTransientError(
					fmt.Errorf("%w %q, waiting for a host with label %s=%s",
						ErrNoAvailableHostInFailureDomain,
						m.Metal3Machine.Spec.FailureDomain,
						FailureDomainLabelName,
						m.Metal3Machine.Spec.FailureDomain),
					requeueAfter)
			}
			m.Log.Info("No available BareMetalHost found for Metal3Machine, requeuing",
				LogFieldMetal3Machine, m.Metal3Machine.Name,
				LogFieldNamespace, m.Metal3Machine.Namespace)
			return "", WithTransientError(errors.New("no available host found. Requeuing"), requeueAfter)
		}
		m.Log.Info("Associating Metal3Machine with selected BareMetalHost",
			LogFieldMetal3Machine, m.Metal3Machine.Name,
			LogFieldHost, host.Name,
			LogFieldNamespace, host.Namespace)
	} else {
		if host.Spec.ConsumerRef != nil && !consumerRefMatches(host.Spec.ConsumerRef, m.Metal3Machine) {
			m.Log.Info("BareMetalHost is claimed by another consumer, waiting for it to be released",
				LogFieldMetal3Machine, m.Metal3Machine.Name,
				LogFieldHost, host.Name,
				LogFieldNamespace, host.Namespace,
				"consumerKind", host.Spec.ConsumerRef.Kind,
				"consumerName", host.Spec.ConsumerRef.Name)
			return "", WithTransientError(fmt.Errorf("BareMetalHost %s is claimed by another consumer", host.Name), requeueAfter)
		}
		m.Log.V(VerbosityLevelDebug).Info("Metal3Machine already associated with BareMetalHost",
			LogFieldMetal3Machine, m.Metal3Machine.Name,
			LogFieldHost, host.Name,
			LogFieldNamespace, host.Namespace)
	}

	if externallyProvisioned(host) {
		return "", externallyProvisionedError(host)
	}

	// A machine bootstrap not ready case is caught in the controller
	// ReconcileNormal function
	err = m.getUserDataSecretName(ctx)
	if err != nil {
		return "", err
	}

	hostBefore := host.DeepCopy()

	m.setHostLabel(ctx, host)

	err = m.setHostConsumerRef(ctx, host)
	if err != nil {
		return "", err
	}

	// If the user did not provide a DataTemplate, we can directly set the host
	// specs, nothing to wait for.
	if m.Metal3Machine.Spec.DataTemplate == nil {
		if err = m.setHostSpec(ctx, host); err != nil {
			return "", err
		}
	}

	if !equality.Semantic.DeepEqual(hostBefore.ObjectMeta, host.ObjectMeta) ||
		!equality.Semantic.DeepEqual(hostBefore.Spec, host.Spec) {
		err = m.patchHost(ctx, host, hostBefore)
		if err != nil {
			if apierrors.IsConflict(err) {
				return "", WithTransientError(fmt.Errorf("conflict updating BareMetalHost %s: %w", host.Name, err), requeueAfter)
			}
			return "", err
		}
	}

	err = m.setBMCSecretLabel(ctx, host)
	if err != nil {
		return "", err
	}

	err = m.ensureAnnotation(ctx, host)
	if err != nil {
		return "", err
	}

	m.Log.Info("Finished associating machine")
	return chosenHostReason, nil
}

// ConvertOwnerRefToConsumerRef migrates a BareMetalHost associated by CAPM3
// before v1.14. Those hosts carry an owner reference to the Metal3Machine, which
// makes the garbage collector delete the host together with the machine. The
// owner reference is removed and the ConsumerRef is set if it is still empty.
func (m *MachineManager) ConvertOwnerRefToConsumerRef(ctx context.Context) error {
	if m.Metal3Machine == nil {
		return nil
	}

	host, err := getHost(ctx, m.Metal3Machine, m.client, m.Log)
	if err != nil || host == nil {
		return err
	}

	refs, found := removeMetal3MachineOwnerRefs(host.OwnerReferences, m.Metal3Machine)
	if !found {
		return nil
	}

	m.Log.Info("Converting Metal3Machine owner reference on BareMetalHost to consumer reference",
		LogFieldMetal3Machine, m.Metal3Machine.Name,
		LogFieldHost, host.Name,
		LogFieldNamespace, host.Namespace)

	hostBefore := host.DeepCopy()
	host.OwnerReferences = refs
	// A host claimed by another consumer only loses the stale owner reference.
	if host.Spec.ConsumerRef == nil {
		host.Spec.ConsumerRef = &corev1.ObjectReference{
			Kind:       metal3MachineKind,
			Name:       m.Metal3Machine.Name,
			Namespace:  m.Metal3Machine.Namespace,
			APIVersion: infrav1.GroupVersion.String(),
		}
	}

	err = m.patchHost(ctx, host, hostBefore)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if apierrors.IsConflict(err) {
		return WithTransientError(fmt.Errorf("conflict updating BareMetalHost %s: %w", host.Name, err), requeueAfter)
	}
	return err
}

// removeMetal3MachineOwnerRefs returns refs without the owner references to the
// given Metal3Machine, and whether any was removed. As in findOwnerRefFromList,
// neither UID (it changes on pivot) nor API version is compared.
func removeMetal3MachineOwnerRefs(refs []metav1.OwnerReference, m3m *infrav1.Metal3Machine) ([]metav1.OwnerReference, bool) {
	kept := make([]metav1.OwnerReference, 0, len(refs))
	for _, ref := range refs {
		gv, err := schema.ParseGroupVersion(ref.APIVersion)
		if err == nil && ref.Kind == metal3MachineKind && ref.Name == m3m.Name &&
			gv.Group == infrav1.GroupVersion.Group {
			continue
		}
		kept = append(kept, ref)
	}
	return kept, len(kept) != len(refs)
}

// getUserDataSecretName resolves the userData secret reference for the BareMetalHost.
// If Metal3Machine.Spec.UserData is set, it is used directly but must reference the
// same namespace as the Metal3Machine (cross-namespace references are rejected).
// Otherwise, the bootstrap DataSecretName or ConfigRef from the CAPI Machine is used.
func (m *MachineManager) getUserDataSecretName(_ context.Context) error {
	if m.Metal3Machine.Status.UserData != nil {
		return nil
	}

	if m.Metal3Machine.Spec.UserData != nil {
		if m.Metal3Machine.Spec.UserData.Namespace != "" && m.Metal3Machine.Spec.UserData.Namespace != m.Metal3Machine.Namespace {
			return fmt.Errorf("cross-namespace secret reference is not allowed for userData (namespace %q does not match %q)",
				m.Metal3Machine.Spec.UserData.Namespace, m.Metal3Machine.Namespace)
		}
		m.Metal3Machine.Status.UserData = m.Metal3Machine.Spec.UserData
	}

	// if datasecretname is set just pass the reference.
	if m.Machine.Spec.Bootstrap.DataSecretName != nil {
		m.Metal3Machine.Status.UserData = &corev1.SecretReference{
			Name:      *m.Machine.Spec.Bootstrap.DataSecretName,
			Namespace: m.Machine.Namespace,
		}
		return nil
	} else if m.Machine.Spec.Bootstrap.ConfigRef.IsDefined() {
		m.Metal3Machine.Status.UserData = &corev1.SecretReference{
			Name:      m.Machine.Spec.Bootstrap.ConfigRef.Name,
			Namespace: m.Machine.Namespace,
		}
	}
	return nil
}

// Delete deletes a metal3 machine and is invoked by the Machine Controller.
func (m *MachineManager) Delete(ctx context.Context) error {
	m.Log.Info("Deleting metal3 machine", LogFieldMetal3Machine, m.Metal3Machine.Name)

	if Capm3FastTrack == "" {
		Capm3FastTrack = "false"
		m.Log.Info("Capm3FastTrack is not set, setting it to default value false")
	}
	host, err := getHost(ctx, m.Metal3Machine, m.client, m.Log)
	if err != nil {
		return err
	}
	if host == nil {
		m.Log.Info("host not found for metal3machine", LogFieldMetal3Machine, m.Metal3Machine.Name)
		return nil
	}

	var bmhUpdated bool
	hostBefore := host.DeepCopy()

	// If this BMH was originally associated to the M3M by a CAPM3 controller
	// that had version < v1.14.4, there is chance that the BMH still
	// has the legacy ownership reference that could cause unwanted BMH
	// deletion if left there.
	host.OwnerReferences, bmhUpdated = removeMetal3MachineOwnerRefs(host.OwnerReferences, m.Metal3Machine)

	if host.Spec.ConsumerRef != nil {
		// don't remove the ConsumerRef if it references some other  metal3 machine
		if !consumerRefMatches(host.Spec.ConsumerRef, m.Metal3Machine) {
			m.Log.Info("host already associated with another metal3 machine",
				LogFieldHost, host.Name)
			// Strip the owner ref even in this edge case when the consumer ref does not match.
			// The combination of stale owner ref + faulty prior BMH cleanup may induce a situation
			// where the stale owner ref points to the currently reconciled M3M while the consumer ref
			// points to something else.
			if bmhUpdated {
				if err = m.patchHost(ctx, host, hostBefore); err != nil {
					if apierrors.IsNotFound(err) {
						return nil
					}
					if apierrors.IsConflict(err) {
						return WithTransientError(fmt.Errorf("conflict updating BareMetalHost %s: %w", host.Name, err), 0*time.Second)
					}
					return err
				}
			}
			return nil
		}

		// Remove clusterLabel from BMC secret.
		tmpBMCSecret, errBMC := m.getBMCSecret(ctx, host)
		if errBMC != nil && apierrors.IsNotFound(errBMC) {
			m.Log.Info("BMC credential not found for BareMetalhost", LogFieldHost, host.Name)
		} else if errBMC == nil && tmpBMCSecret != nil {
			m.Log.Info("Deleting cluster label from BMC credential", "bmccredential", host.Spec.BMC.CredentialsName)
			if tmpBMCSecret.Labels != nil && tmpBMCSecret.Labels[clusterv1.ClusterNameLabel] == m.Machine.Spec.ClusterName {
				delete(tmpBMCSecret.Labels, clusterv1.ClusterNameLabel)
				errBMC = updateObject(ctx, m.client, tmpBMCSecret)
				if errBMC != nil {
					var reconcileError ReconcileError
					if !(errors.As(errBMC, &reconcileError) && reconcileError.IsTransient()) {
						m.Log.Info("Failed to delete the clusterLabel from BMC Secret")
					}
					return errBMC
				}
			}
		}

		if host.Spec.Image != nil {
			host.Spec.Image = nil
			bmhUpdated = true
		}
		if host.Spec.CustomDeploy != nil {
			host.Spec.CustomDeploy = nil
			bmhUpdated = true
		}
		if m.Metal3Machine.Status.UserData != nil && host.Spec.UserData != nil {
			host.Spec.UserData = nil
			bmhUpdated = true
		}
		if m.Metal3Machine.Status.MetaData != nil && host.Spec.MetaData != nil {
			host.Spec.MetaData = nil
			bmhUpdated = true
		}
		if m.Metal3Machine.Status.NetworkData != nil && host.Spec.NetworkData != nil {
			host.Spec.NetworkData = nil
			bmhUpdated = true
		}

		//	Change bmh's online status to on/off  based on AutomatedCleaningMode and Capm3FastTrack values
		//	|Capm3FastTrack |AutomatedCleaningMode | DisablePowerOff | BMH |
		//		false			disabled				true			turn on
		//		true			disabled				true			turn on
		//		false			enabled					true			turn on
		//		true			enabled					true			turn on
		//		false			disabled				false			turn off
		//		true			disabled				false			turn off
		//		false			metadata				false			turn off
		//		true			metadata				false			turn on

		onlineStatus := host.Spec.Online

		switch {
		case host.Spec.DisablePowerOff:
			host.Spec.Online = true
		case Capm3FastTrack == "true" &&
			host.Spec.AutomatedCleaningMode != "disabled":
			host.Spec.Online = true
		default:
			host.Spec.Online = false
		}
		m.Log.Info("Set host Online field based on DisablePowerOff, AutomatedCleaningMode, and Capm3FastTrack",
			"log file", LogFieldHost,
			"host", host.Name,
			"automatedCleaningMode", host.Spec.AutomatedCleaningMode,
			"hostSpecOnline", host.Spec.Online)

		if onlineStatus != host.Spec.Online {
			bmhUpdated = true
		}

		if bmhUpdated {
			// Update the BMH object, if the error is NotFound, do not return it.
			err = m.patchHost(ctx, host, hostBefore)
			if err != nil {
				if apierrors.IsNotFound(err) {
					return nil
				}
				if apierrors.IsConflict(err) {
					return WithTransientError(fmt.Errorf("conflict updating BareMetalHost %s: %w", host.Name, err), 0*time.Second)
				}
				return err
			}

			msg := "deprovisioning BareMetalHost, requeuing"
			m.Log.Info(msg)
			return WithTransientError(errors.New(msg), 0*time.Second)
		}

		var waiting bool
		switch host.Status.Provisioning.State {
		case bmov1alpha1.StateRegistering,
			bmov1alpha1.StateMatchProfile, bmov1alpha1.StateInspecting,
			bmov1alpha1.StateReady, bmov1alpha1.StateAvailable, bmov1alpha1.StateNone,
			bmov1alpha1.StateUnmanaged:
			// Host is not provisioned.
			waiting = false
		case bmov1alpha1.StateExternallyProvisioned:
			// We have no control over provisioning, so just wait until the
			// host is powered off.
			waiting = host.Status.PoweredOn
		case bmov1alpha1.StatePreparing, bmov1alpha1.StateProvisioning, bmov1alpha1.StateProvisioned,
			bmov1alpha1.StateDeprovisioning, bmov1alpha1.StatePoweringOffBeforeDelete,
			bmov1alpha1.StateDeleting:
			waiting = true
		default:
			waiting = true
		}
		if waiting {
			msg := "deprovisioning BareMetalHost, requeuing"
			m.Log.Info(msg)
			return WithTransientError(errors.New(msg), requeueAfter)
		}
		host.Spec.ConsumerRef = nil

		if m.Cluster != nil {
			// If cluster has DeletionTimestamp set, skip checking if nodeReuse
			// feature is enabled.
			if m.Cluster.DeletionTimestamp.IsZero() {
				// Fetch corresponding Metal3MachineTemplate, to see if nodeReuse
				// feature is enabled. If set to true, check the machine role. In case
				// machine role is ControlPlane, set nodeReuseLabelName to ControlPlane
				// name, otherwise to MachineDeployment name.
				m.Log.Info("Getting Metal3MachineTemplate")
				if m.Metal3Machine == nil {
					return errors.New("metal3Machine associated with Metal3MachineTemplate is not found")
				}
				var m3mt *infrav1.Metal3MachineTemplate
				m3mt, err = m.getMetal3MachineTemplate(ctx)
				if err != nil {
					return fmt.Errorf("cannot get Metal3MachineTemplate: %w", err)
				}
				if m3mt == nil {
					// we are here, because while normal deprovisioning, Metal3MachineTemplate will be deleted first
					// and we can't get it even though Metal3Machine has reference to it. We consider it nil and move
					// forward with normal deprovisioning.
					m.Log.Info("Metal3MachineTemplate associated with Metal3Machine is deleted",
						LogFieldHost, host.Name)
				} else {
					m.Log.Info("Found Metal3machineTemplate", "metal3machineTemplate", m3mt.Name)
					if ptr.Deref(m3mt.Spec.NodeReuse, false) {
						if host.Labels == nil {
							host.Labels = make(map[string]string)
						}
						// Check if machine is ControlPlane
						if m.isControlPlane() {
							// Fetch ControlPlane name for controlplane machine
							m.Log.Info("Fetch ControlPlane name while deprovisioning host", LogFieldHost, host.Name)
							var cpName string
							cpName, err = m.getControlPlaneName(ctx)
							if err != nil {
								return err
							}
							// Set nodeReuseLabelName on the host to ControlPlane name
							m.Log.Info("Setting nodeReuseLabelName in host to fetched ControlPlane", LogFieldHost, host.Name, LogFieldControlPlane, cpName)
							host.Labels[nodeReuseLabelName] = cpName
						} else {
							// Fetch MachineDeployment name for worker machine
							m.Log.Info("Fetch MachineDeployment name while deprovisioning host", LogFieldHost, host.Name)
							var mdName string
							mdName, err = m.getMachineDeploymentName(ctx)
							if err != nil {
								return err
							}
							// Set nodeReuseLabelName on the host to MachineDeployment name
							m.Log.Info("Setting nodeReuseLabelName in host to fetched MachineDeployment", LogFieldHost, host.Name, LogFieldMachineDeployment, mdName)
							host.Labels[nodeReuseLabelName] = mdName
						}
						host.Spec.ConsumerRef = &corev1.ObjectReference{
							Name:       m.Cluster.Name,
							Namespace:  m.Cluster.Namespace,
							APIVersion: clusterv1.GroupVersion.String(),
							Kind:       "Cluster",
						}
					}
				}
			}
		}

		if host.Labels != nil && host.Labels[clusterv1.ClusterNameLabel] == m.Machine.Spec.ClusterName {
			delete(host.Labels, clusterv1.ClusterNameLabel)
		}

		m.Log.Info("Removing Paused Annotation (if any)")
		if host.Annotations != nil && host.Annotations[bmov1alpha1.PausedAnnotation] == PausedAnnotationKey {
			delete(host.Annotations, bmov1alpha1.PausedAnnotation)
		}

		// Remove any power off annotation left behind by the remediation
		// controller. If the owning Machine is deleted mid-remediation, the
		// Metal3Remediation is garbage collected and the remediation controller
		// never gets to call RemovePowerOffAnnotation, which would leave the host
		// held powered off forever and unusable for future provisioning.
		for key := range host.Annotations {
			if strings.HasPrefix(key, PowerOffAnnotationPrefix) {
				m.Log.Info("Removing orphaned remediation power off annotation",
					LogFieldHost, host.Name, "annotation", key)
				delete(host.Annotations, key)
			}
		}
	}

	// Update the BMH object, if the error is NotFound, do not return it.
	err = m.patchHost(ctx, host, hostBefore)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		if apierrors.IsConflict(err) {
			return WithTransientError(fmt.Errorf("conflict updating BareMetalHost %s: %w", host.Name, err), 0*time.Second)
		}
		return err
	}

	m.Log.Info("finished deleting metal3 machine")
	return nil
}

// Update updates a machine and is invoked by the Machine Controller.
// The host annotation is retained while its host is unavailable to preserve
// the machine's host association during upgrades.
func (m *MachineManager) Update(ctx context.Context) error {
	m.Log.V(VerbosityLevelTrace).Info("Updating Metal3Machine",
		LogFieldMetal3Machine, m.Metal3Machine.Name)

	host, err := getHost(ctx, m.Metal3Machine, m.client, m.Log)
	if err != nil {
		return err
	}
	if host == nil || (host.Spec.ConsumerRef != nil && !consumerRefMatches(host.Spec.ConsumerRef, m.Metal3Machine)) {
		errMessage := "BareMetalHost not found for machine " + m.Machine.Name
		if host != nil {
			errMessage = fmt.Sprintf("BareMetalHost %s is claimed by another consumer", host.Name)
			m.Log.Info("BareMetalHost is claimed by another consumer, waiting for it to be released",
				LogFieldMetal3Machine, m.Metal3Machine.Name,
				LogFieldHost, host.Name,
				LogFieldNamespace, host.Namespace,
				"consumerKind", host.Spec.ConsumerRef.Kind,
				"consumerName", host.Spec.ConsumerRef.Name)
		}
		m.Metal3Machine.Status.FailureDomain = ""
		return WithTransientError(errors.New(errMessage), requeueAfter)
	}
	m.Log.V(VerbosityLevelDebug).Info("Found BareMetalHost for update",
		LogFieldMetal3Machine, m.Metal3Machine.Name,
		LogFieldHost, host.Name)

	if externallyProvisioned(host) {
		return externallyProvisionedError(host)
	}

	if err = m.WaitForM3Metadata(ctx); err != nil {
		return err
	}

	hostBefore := host.DeepCopy()

	// ensure that the BMH specs are correctly set.
	err = m.setHostConsumerRef(ctx, host)
	if err != nil {
		return err
	}

	// ensure that the BMH specs are correctly set.
	err = m.setHostSpec(ctx, host)
	if err != nil {
		return err
	}

	if !equality.Semantic.DeepEqual(hostBefore.ObjectMeta, host.ObjectMeta) ||
		!equality.Semantic.DeepEqual(hostBefore.Spec, host.Spec) {
		err = m.patchHost(ctx, host, hostBefore)
		if err != nil {
			if apierrors.IsConflict(err) {
				return WithTransientError(fmt.Errorf("conflict updating BareMetalHost %s: %w", host.Name, err), requeueAfter)
			}
			return err
		}
	}

	err = m.ensureAnnotation(ctx, host)
	if err != nil {
		return err
	}

	if err := m.updateMachineStatus(ctx, host); err != nil {
		return err
	}

	m.Log.V(VerbosityLevelDebug).Info("Finished updating Metal3Machine",
		LogFieldMetal3Machine, m.Metal3Machine.Name)
	return nil
}

// patchHost writes the changes made to host since hostBefore. The optimistic
// lock rejects the write if the host changed in the meantime, and the merge
// patch keeps host fields that the vendored BareMetalHost API does not know.
func (m *MachineManager) patchHost(ctx context.Context, host, hostBefore *bmov1alpha1.BareMetalHost) error {
	return m.client.Patch(ctx, host, client.MergeFromWithOptions(hostBefore, client.MergeFromWithOptimisticLock{}))
}

// exists tests for the existence of a baremetalHost.
func (m *MachineManager) exists(ctx context.Context) (bool, error) {
	m.Log.V(VerbosityLevelTrace).Info("Checking if BareMetalHost exists for Metal3Machine",
		LogFieldMetal3Machine, m.Metal3Machine.Name)
	host, err := getHost(ctx, m.Metal3Machine, m.client, m.Log)
	if err != nil {
		return false, err
	}
	if host == nil {
		m.Log.V(VerbosityLevelDebug).Info("BareMetalHost does not exist",
			LogFieldMetal3Machine, m.Metal3Machine.Name)
		return false, nil
	}
	m.Log.V(VerbosityLevelDebug).Info("BareMetalHost exists",
		LogFieldMetal3Machine, m.Metal3Machine.Name,
		LogFieldHost, host.Name)
	return true, nil
}

// getHost gets the associated host by looking for an annotation on the machine
// that contains a reference to the host. Returns nil if not found. Assumes the
// host is in the same namespace as the machine.
func (m *MachineManager) getHost(ctx context.Context) (*bmov1alpha1.BareMetalHost, *patch.Helper, error) {
	m.Log.V(VerbosityLevelTrace).Info("Getting BareMetalHost for Metal3Machine",
		LogFieldMetal3Machine, m.Metal3Machine.Name)
	host, err := getHost(ctx, m.Metal3Machine, m.client, m.Log)
	if err != nil || host == nil {
		return host, nil, err
	}
	m.Log.V(VerbosityLevelTrace).Info("Found BareMetalHost",
		LogFieldMetal3Machine, m.Metal3Machine.Name,
		LogFieldHost, host.Name)
	helper, err := patch.NewHelper(host, m.client)
	return host, helper, err
}

func getHost(ctx context.Context, m3Machine *infrav1.Metal3Machine, cl client.Client,
	mLog logr.Logger,
) (*bmov1alpha1.BareMetalHost, error) {
	annotations := m3Machine.ObjectMeta.GetAnnotations()
	if annotations == nil {
		return nil, nil //nolint:nilnil
	}
	hostAnnotationValue, ok := annotations[HostAnnotation]
	if !ok {
		return nil, nil //nolint:nilnil
	}
	// The namespace prefix is ignored; the Metal3Machine's own namespace is always used
	// to prevent cross-namespace BareMetalHost references regardless of annotation content.
	_, hostName, err := cache.SplitMetaNamespaceKey(hostAnnotationValue)
	if err != nil {
		mLog.Error(err, "Error parsing annotation value",
			"annotation key", HostAnnotation,
			"annotation value", hostAnnotationValue)
		return nil, err
	}

	host := bmov1alpha1.BareMetalHost{}
	key := client.ObjectKey{
		Name:      hostName,
		Namespace: m3Machine.Namespace,
	}
	err = cl.Get(ctx, key, &host)
	if apierrors.IsNotFound(err) {
		mLog.Info("Annotated host not found",
			LogFieldHost, hostName,
			LogFieldNamespace, m3Machine.Namespace)
		return nil, nil //nolint:nilnil
	} else if err != nil {
		return nil, err
	}
	return &host, nil
}

// chooseHost iterates through known BareMetalHosts and selects one to associate
// with the Metal3Machine. It first checks if any host already has a ConsumerRef
// pointing to this machine, and returns it immediately if found. Otherwise it
// builds two candidate lists: hosts with a matching nodeReuse label, and hosts
// without one that are in Ready/Available state. Hosts with a matching nodeReuse
// label take priority; if any such host is not yet in Ready/Available state,
// the function requeues rather than falling back to another host.
//
// Returns:
//   - *bmov1alpha1.BareMetalHost: the chosen host, or nil if none is available yet.
//   - string: a v1beta2 reason string indicating how the host was selected
//     (e.g. AssociateBareMetalHostSuccessReason or
//     AssociateBareMetalHostViaNodeReuseSuccessReason).
//   - error: non-nil if a transient error occurred (e.g. a nodeReuse host is not
//     yet ready).
func (m *MachineManager) chooseHost(ctx context.Context) (*bmov1alpha1.BareMetalHost, string, error) {
	m.Log.V(VerbosityLevelTrace).Info("Choosing BareMetalHost for Metal3Machine",
		LogFieldMetal3Machine, m.Metal3Machine.Name)
	labelSelector, err := hostLabelSelectorForMachine(m.Metal3Machine, m.Log)
	if err != nil {
		return nil, "", err
	}

	hosts := bmov1alpha1.BareMetalHostList{}
	err = m.client.List(ctx, &hosts,
		client.InNamespace(m.Metal3Machine.Namespace),
		client.MatchingLabelsSelector{Selector: labelSelector},
	)
	if err != nil {
		return nil, "", err
	}
	m.Log.V(VerbosityLevelDebug).Info("Found candidate BareMetalHosts",
		LogFieldMetal3Machine, m.Metal3Machine.Name,
		LogFieldCount, len(hosts.Items))

	availableHosts := []*bmov1alpha1.BareMetalHost{}
	availableHostsWithNodeReuse := []*bmov1alpha1.BareMetalHost{}

	for i, host := range hosts.Items {
		if host.Spec.ConsumerRef != nil && consumerRefMatches(host.Spec.ConsumerRef, m.Metal3Machine) {
			m.Log.Info("Found host with existing ConsumerRef", LogFieldHost, host.Name)
			return &hosts.Items[i], infrav1.AssociateBareMetalHostSuccessReason, nil
		}
		if m.nodeReuseLabelExists(ctx, &host) {
			if !m.nodeReuseLabelMatches(ctx, &host) {
				continue
			}
		} else if host.Spec.ConsumerRef != nil || externallyProvisioned(&host) {
			continue
		}
		if host.GetDeletionTimestamp() != nil {
			continue
		}
		if host.Status.ErrorMessage != "" {
			continue
		}

		// continue if BaremetalHost is paused or marked with UnhealthyAnnotation.
		annotations := host.GetAnnotations()
		if annotations != nil {
			if _, ok := annotations[bmov1alpha1.PausedAnnotation]; ok {
				continue
			}
			if _, ok := annotations[infrav1.UnhealthyAnnotation]; ok {
				continue
			}
			if _, ok := annotations[infrav1.UnhealthyAnnotationDeprecated]; ok {
				m.Log.Info("WARNING: BareMetalHost has deprecated unhealthy annotation, please migrate to capm3.metal3.io/unhealthy", "host", host.Name)
				continue
			}
		}

		if m.nodeReuseLabelExists(ctx, &host) && m.nodeReuseLabelMatches(ctx, &host) {
			m.Log.Info("Found host with nodeReuseLabelName and it matches, adding it to availableHostsWithNodeReuse list", LogFieldHost, host.Name)
			availableHostsWithNodeReuse = append(availableHostsWithNodeReuse, &hosts.Items[i])
		} else if !m.nodeReuseLabelExists(ctx, &host) {
			switch host.Status.Provisioning.State {
			case bmov1alpha1.StateReady, bmov1alpha1.StateAvailable:
				// Break out of the switch
			case bmov1alpha1.StateNone, bmov1alpha1.StateUnmanaged, bmov1alpha1.StateRegistering, bmov1alpha1.StateMatchProfile,
				bmov1alpha1.StatePreparing, bmov1alpha1.StateProvisioning, bmov1alpha1.StateProvisioned, bmov1alpha1.StateExternallyProvisioned,
				bmov1alpha1.StateDeprovisioning, bmov1alpha1.StateInspecting, bmov1alpha1.StatePoweringOffBeforeDelete, bmov1alpha1.StateDeleting:
				continue
			default:
				continue
			}
			m.Log.Info("Host matched hostSelector for Metal3Machine, adding it to availableHosts list", LogFieldHost, host.Name)
			availableHosts = append(availableHosts, &hosts.Items[i])
		}
	}

	m.Log.Info("Host count available with nodeReuseLabelName while choosing host for Metal3 machine", "hostcount", len(availableHostsWithNodeReuse))
	m.Log.Info("Host count available while choosing host for Metal3 machine", "hostcount", len(availableHosts))
	if len(availableHostsWithNodeReuse) == 0 && len(availableHosts) == 0 {
		return nil, "", nil
	}

	// choose a host.
	var chosenHost *bmov1alpha1.BareMetalHost
	chooseHostReason := infrav1.AssociateBareMetalHostSuccessReason
	// If there are hosts with nodeReuseLabelName:
	if len(availableHostsWithNodeReuse) != 0 {
		for _, host := range availableHostsWithNodeReuse {
			if externallyProvisioned(host) {
				return nil, "", externallyProvisionedError(host)
			}
			// Build list of hosts in Ready state with nodeReuseLabelName
			hostsInAvailableStateWithNodeReuse := []*bmov1alpha1.BareMetalHost{}
			// Build list of hosts in any other state than Ready state with nodeReuseLabelName
			hostsInNotAvailableStateWithNodeReuse := []*bmov1alpha1.BareMetalHost{}
			if host.Status.Provisioning.State == bmov1alpha1.StateReady || host.Status.Provisioning.State == bmov1alpha1.StateAvailable {
				hostsInAvailableStateWithNodeReuse = append(hostsInAvailableStateWithNodeReuse, host)
			} else {
				hostsInNotAvailableStateWithNodeReuse = append(hostsInNotAvailableStateWithNodeReuse, host)
			}

			// If host is found in `Ready` state, pick it
			if len(hostsInAvailableStateWithNodeReuse) != 0 {
				m.Log.Info("Found host(s) with nodeReuseLabelName in Ready/Available state, choosing the host", "availabeHostCount", len(hostsInAvailableStateWithNodeReuse), LogFieldHost, host.Name)
				var picked *bmov1alpha1.BareMetalHost
				picked, err = m.pickHost(hostsInAvailableStateWithNodeReuse)
				if err != nil {
					m.Log.Error(err, "Failed to choose host, not choosing host")
					return nil, "", err
				}
				if picked != nil {
					chosenHost = picked
					chooseHostReason = infrav1.AssociateBareMetalHostViaNodeReuseSuccessReason
				}
			} else if len(hostsInNotAvailableStateWithNodeReuse) != 0 {
				errMessage := fmt.Sprint("Found BareMetalHost(s) with nodeReuseLabelName in not-available state, requeuing the BareMetalHost", "notAvailabeHostCount", len(hostsInNotAvailableStateWithNodeReuse), "hoststate", host.Status.Provisioning.State, "host", host.Name)
				m.Log.Info(errMessage)
				return nil, "", WithTransientError(errors.New(errMessage), requeueAfter)
			}
		}
	} else {
		// If there are no hosts with nodeReuseLabelName, fall back
		// to the current flow and select hosts randomly.
		m.Log.Info("host(s) count available, choosing a random host", "availabeHostCount", len(availableHosts))
		chosenHost, err = m.pickHost(availableHosts)
		if err != nil {
			m.Log.Error(err, "Failed to choose host, not choosing host")
			return nil, "", err
		}
	}

	if chosenHost == nil {
		return nil, "", err
	}
	return chosenHost, chooseHostReason, err
}

// hostLabelSelectorForMachine builds a label selector from the Metal3Machine's host selector.
func hostLabelSelectorForMachine(machine *infrav1.Metal3Machine, log logr.Logger) (labels.Selector, error) {
	labelSelector := labels.NewSelector()

	// Return empty selector if HostSelector is not defined
	if machine.Spec.HostSelector == nil {
		return labelSelector, nil
	}

	for labelKey, labelVal := range machine.Spec.HostSelector.MatchLabels {
		log.Info("Adding requirement to match label",
			"label key", labelKey,
			"label value", labelVal)
		r, err := labels.NewRequirement(labelKey, selection.Equals, []string{labelVal})
		if err != nil {
			log.Error(err, "Failed to create MatchLabel requirement, not choosing host")
			return nil, err
		}
		labelSelector = labelSelector.Add(*r)
	}

	for _, req := range machine.Spec.HostSelector.MatchExpressions {
		log.Info("Adding requirement to match label",
			"label key", req.Key,
			"label operator", req.Operator,
			"label value", req.Values)
		lowercaseOperator := selection.Operator(strings.ToLower(string(req.Operator)))
		r, err := labels.NewRequirement(req.Key, lowercaseOperator, req.Values)
		if err != nil {
			log.Error(err, "Failed to create MatchExpression requirement, not choosing host")
			return nil, err
		}
		labelSelector = labelSelector.Add(*r)
	}
	return labelSelector, nil
}

// consumerRefMatches returns a boolean based on whether the consumer
// reference and bare metal machine metadata match.
func consumerRefMatches(consumer *corev1.ObjectReference, m3machine *infrav1.Metal3Machine) bool {
	if m3machine == nil || consumer == nil {
		return false
	}
	if consumer.Name != m3machine.Name {
		return false
	}
	if consumer.Namespace != m3machine.Namespace {
		return false
	}
	if consumer.Kind != metal3MachineKind {
		return false
	}

	// Older releases could write a consumer reference without an API version.
	if consumer.APIVersion == "" {
		return true
	}

	// Parse and compare Group from consumer APIVersion
	gv, err := schema.ParseGroupVersion(consumer.APIVersion)
	if err != nil {
		// If we cannot parse it, it certainly does not match.
		return false
	}
	return gv.Group == infrav1.GroupVersion.Group
}

// nodeReuseLabelMatches returns true if nodeReuseLabelName matches ControlPlane or MachineDeployment name on the host.
func (m *MachineManager) nodeReuseLabelMatches(ctx context.Context, host *bmov1alpha1.BareMetalHost) bool {
	if host == nil {
		return false
	}
	if host.Labels == nil {
		return false
	}
	if m.isControlPlane() {
		cp, err := m.getControlPlaneName(ctx)
		if err != nil {
			return false
		}
		if host.Labels[nodeReuseLabelName] == "" {
			return false
		}
		if host.Labels[nodeReuseLabelName] != cp {
			return false
		}
		m.Log.Info("nodeReuseLabelName on the host matches ControlPlane name", LogFieldHost, host.Name, LogFieldControlPlane, cp)
		return true
	}
	md, err := m.getMachineDeploymentName(ctx)
	if err != nil {
		return false
	}
	if host.Labels[nodeReuseLabelName] == "" {
		return false
	}
	if host.Labels[nodeReuseLabelName] != md {
		return false
	}
	m.Log.Info("nodeReuseLabelName on the host matches MachineDeployment", LogFieldHost, host.Name, LogFieldMachineDeployment, md)
	return true
}

// nodeReuseLabelExists returns true if host contains nodeReuseLabelName label.
func (m *MachineManager) nodeReuseLabelExists(_ context.Context, host *bmov1alpha1.BareMetalHost) bool {
	if host == nil {
		return false
	}
	if host.Labels == nil {
		return false
	}
	_, ok := host.Labels[nodeReuseLabelName]
	if ok {
		m.Log.Info("nodeReuseLabelName exists on the host", LogFieldHost, host.Name)
	}
	return ok
}

// getBMCSecret will return the BMCSecret associated with BMH.
func (m *MachineManager) getBMCSecret(ctx context.Context, host *bmov1alpha1.BareMetalHost) (*corev1.Secret, error) {
	if host == nil {
		return nil, errors.New("host is empty")
	} else if host.Spec.BMC.CredentialsName == "" {
		return nil, nil //nolint:nilnil
	}
	tmpBMCSecret := corev1.Secret{}
	key := host.CredentialsKey()
	err := m.client.Get(ctx, key, &tmpBMCSecret)
	if err != nil {
		m.Log.Error(err, "Cannot retrieve BMC credential for BareMetalhost", LogFieldHost, host.Name)
		return nil, err
	}
	return &tmpBMCSecret, nil
}

// setBMCSecretLabel will set the set cluster.x-k8s.io/cluster-name to BMCSecret.
func (m *MachineManager) setBMCSecretLabel(ctx context.Context, host *bmov1alpha1.BareMetalHost) error {
	tmpBMCSecret, err := m.getBMCSecret(ctx, host)
	if err != nil {
		return err
	}

	if tmpBMCSecret != nil {
		if tmpBMCSecret.Labels == nil {
			tmpBMCSecret.Labels = make(map[string]string)
		}
		tmpBMCSecret.Labels[clusterv1.ClusterNameLabel] = m.Machine.Spec.ClusterName
		return updateObject(ctx, m.client, tmpBMCSecret)
	}

	return nil
}

// setHostLabel will set the set cluster.x-k8s.io/cluster-name to bmh.
func (m *MachineManager) setHostLabel(_ context.Context, host *bmov1alpha1.BareMetalHost) {
	if host.Labels == nil {
		host.Labels = make(map[string]string)
	}
	host.Labels[clusterv1.ClusterNameLabel] = m.Machine.Spec.ClusterName
}

// setHostSpec will ensure the host's Spec is set according to the machine's
// details. It will then update the host via the kube API. If UserData does not
// include a Namespace, it will default to the Metal3Machine's namespace.
func (m *MachineManager) setHostSpec(_ context.Context, host *bmov1alpha1.BareMetalHost) error {
	// We only want to update the image setting if the host does not
	// already have an image.
	//
	// A host with an existing image or customDeploy is already provisioned
	// and upgrades are not supported at this time. To re-provision a
	// host, we must fully deprovision it and then provision it again.
	// Not provisioning while we do not have the UserData.
	if host.Spec.Image == nil && host.Spec.CustomDeploy == nil && m.Metal3Machine.Status.UserData != nil {
		// Ensure either Image or CustomDeploy is configured
		imageConfigured := m.Metal3Machine.Spec.Image.URL != ""
		customDeployConfigured := m.Metal3Machine.Spec.CustomDeploy.Method != ""

		if !imageConfigured && !customDeployConfigured {
			logger := m.Log.WithValues("Metal3Machine", m.Metal3Machine.Name)
			logger.Error(nil, "Neither Image nor CustomDeploy is configured on Metal3Machine, unable to provision")
			return fmt.Errorf("Metal3Machine %s has neither Image.URL nor CustomDeploy.Method configured", m.Metal3Machine.Name)
		}

		if imageConfigured {
			host.Spec.Image = &bmov1alpha1.Image{
				URL:          m.Metal3Machine.Spec.Image.URL,
				Checksum:     ptr.Deref(m.Metal3Machine.Spec.Image.Checksum, ""),
				ChecksumType: bmov1alpha1.ChecksumType(m.Metal3Machine.Spec.Image.ChecksumType),
				DiskFormat:   &m.Metal3Machine.Spec.Image.DiskFormat,
			}
		}
		if customDeployConfigured {
			host.Spec.CustomDeploy = &bmov1alpha1.CustomDeploy{
				Method: m.Metal3Machine.Spec.CustomDeploy.Method,
			}
		}
		host.Spec.UserData = m.Metal3Machine.Status.UserData
		if host.Spec.UserData != nil {
			if host.Spec.UserData.Namespace == "" {
				host.Spec.UserData.Namespace = host.Namespace
			} else if host.Spec.UserData.Namespace != m.Metal3Machine.Namespace {
				return fmt.Errorf("cross-namespace secret reference is not allowed for userData on host %s", host.Name)
			}
		}

		// Set metadata from gathering from Spec.metadata and from the template.
		if m.Metal3Machine.Status.MetaData != nil {
			host.Spec.MetaData = m.Metal3Machine.Status.MetaData
		}
		if host.Spec.MetaData != nil {
			if host.Spec.MetaData.Namespace == "" {
				host.Spec.MetaData.Namespace = m.Machine.Namespace
			} else if host.Spec.MetaData.Namespace != m.Metal3Machine.Namespace {
				return fmt.Errorf("cross-namespace secret reference is not allowed for metaData on host %s", host.Name)
			}
		}
		if m.Metal3Machine.Status.NetworkData != nil {
			host.Spec.NetworkData = m.Metal3Machine.Status.NetworkData
		}
		if host.Spec.NetworkData != nil {
			if host.Spec.NetworkData.Namespace == "" {
				host.Spec.NetworkData.Namespace = m.Machine.Namespace
			} else if host.Spec.NetworkData.Namespace != m.Metal3Machine.Namespace {
				return fmt.Errorf("cross-namespace secret reference is not allowed for networkData on host %s", host.Name)
			}
		}
	}
	// Set automatedCleaningMode from metal3Machine.spec.automatedCleaningMode.
	if m.Metal3Machine.Spec.AutomatedCleaningMode != "" {
		if host.Spec.AutomatedCleaningMode != bmov1alpha1.AutomatedCleaningMode(m.Metal3Machine.Spec.AutomatedCleaningMode) {
			host.Spec.AutomatedCleaningMode = bmov1alpha1.AutomatedCleaningMode(m.Metal3Machine.Spec.AutomatedCleaningMode)
		}
	}

	host.Spec.Online = true

	return nil
}

// setHostConsumerRef will ensure the host's Spec is set to link to this
// Metal3Machine.
func (m *MachineManager) setHostConsumerRef(_ context.Context, host *bmov1alpha1.BareMetalHost) error {
	host.Spec.ConsumerRef = &corev1.ObjectReference{
		Kind:       metal3MachineKind,
		Name:       m.Metal3Machine.Name,
		Namespace:  m.Metal3Machine.Namespace,
		APIVersion: infrav1.GroupVersion.String(),
	}

	// Delete nodeReuseLabelName from host.
	m.Log.Info("Deleting nodeReuseLabelName from host, if any")

	labels := host.GetLabels()
	if labels != nil {
		if _, ok := labels[nodeReuseLabelName]; ok {
			delete(host.Labels, nodeReuseLabelName)
			m.Log.Info("Finished deleting nodeReuseLabelName")
		}
	}

	return nil
}

// ensureAnnotation makes sure the machine has an annotation that references the
// host and uses the API to update the machine if necessary.
func (m *MachineManager) ensureAnnotation(_ context.Context, host *bmov1alpha1.BareMetalHost) error {
	annotations := m.Metal3Machine.ObjectMeta.GetAnnotations()
	if annotations == nil {
		annotations = make(map[string]string)
	}
	hostKey, err := cache.MetaNamespaceKeyFunc(host)
	if err != nil {
		m.Log.Error(err, "Error parsing annotation value", "annotation key", hostKey)
		return err
	}
	existing, ok := annotations[HostAnnotation]
	if ok {
		if existing == hostKey {
			return nil
		}
		m.Log.Info("Warning: found stray annotation for host on machine. Overwriting.", LogFieldHost, existing)
	}
	annotations[HostAnnotation] = hostKey
	m.Metal3Machine.ObjectMeta.SetAnnotations(annotations)

	return nil
}

// HasAnnotation makes sure the machine has an annotation that references a host.
func (m *MachineManager) HasAnnotation() bool {
	annotations := m.Metal3Machine.ObjectMeta.GetAnnotations()
	if annotations == nil {
		return false
	}
	_, ok := annotations[HostAnnotation]
	return ok
}

// SetError sets the ErrorMessage and ErrorReason fields on the machine and logs
// the message. It assumes the reason is invalid configuration, since that is
// currently the only relevant MachineStatusError choice.
func (m *MachineManager) SetError(message string, reason capierrors.MachineStatusError) {
	if m.Metal3Machine.Status.Deprecated == nil {
		m.Metal3Machine.Status.Deprecated = &infrav1.Metal3MachineDeprecatedStatus{}
	}
	if m.Metal3Machine.Status.Deprecated.V1Beta1 == nil {
		m.Metal3Machine.Status.Deprecated.V1Beta1 = &infrav1.Metal3MachineV1Beta1DeprecatedStatus{}
	}
	m.Metal3Machine.Status.Deprecated.V1Beta1.FailureMessage = &message
	m.Metal3Machine.Status.Deprecated.V1Beta1.FailureReason = &reason
}

// SetV1Beta1ConditionToFalse sets Metal3Machine condition status to False.
func (m *MachineManager) SetV1Beta1ConditionToFalse(t clusterv1.ConditionType, reason string, severity clusterv1.ConditionSeverity, messageFormat string, messageArgs ...any) {
	deprecatedv1beta1conditions.MarkFalse(m.Metal3Machine, t, reason, severity, messageFormat, messageArgs...)
}

// SetV1Beta1ConditionToTrue sets Metal3Machine condition status to True.
func (m *MachineManager) SetV1Beta1ConditionToTrue(t clusterv1.ConditionType) {
	deprecatedv1beta1conditions.MarkTrue(m.Metal3Machine, t)
}

// SetCondition sets a condition in Metal3Machine status.
func (m *MachineManager) SetCondition(conditionType string, status metav1.ConditionStatus, reason string, message string) {
	conditions.Set(m.Metal3Machine, metav1.Condition{
		Type:    conditionType,
		Status:  status,
		Reason:  reason,
		Message: message,
	})
}

func (m *MachineManager) CloudProviderEnabled() bool {
	if m.Metal3Cluster.Spec.CloudProviderEnabled != nil && *m.Metal3Cluster.Spec.CloudProviderEnabled {
		return true
	}
	return false
}

// updateMachineStatus updates a Metal3Machine object's status.
func (m *MachineManager) updateMachineStatus(ctx context.Context, host *bmov1alpha1.BareMetalHost) error {
	addrs, err := m.nodeAddresses(ctx, host)
	if err != nil {
		return err
	}

	metal3MachineOld := m.Metal3Machine.DeepCopy()

	m.Metal3Machine.Status.Addresses = addrs
	// Report the failure domain of the associated host. It is taken from the
	// host label on every update so that it follows the host, and it is empty
	// when the host carries no label.
	m.Metal3Machine.Status.FailureDomain = ""
	if host != nil {
		m.Metal3Machine.Status.FailureDomain = host.Labels[FailureDomainLabelName]
	}

	deprecatedv1beta1conditions.MarkTrue(m.Metal3Machine, infrav1.AssociateBMHV1Beta1Condition)

	// Only set v1beta2 condition if it's not already true
	existingCondition := conditions.Get(m.Metal3Machine, infrav1.AssociateBareMetalHostCondition)
	if existingCondition == nil || existingCondition.Status != metav1.ConditionTrue {
		conditions.Set(m.Metal3Machine, metav1.Condition{
			Type:   infrav1.AssociateBareMetalHostCondition,
			Status: metav1.ConditionTrue,
			Reason: infrav1.AssociateBareMetalHostSuccessReason,
		})
	}

	if equality.Semantic.DeepEqual(m.Metal3Machine.Status, metal3MachineOld.Status) {
		// Status did not change
		return nil
	}

	now := metav1.Now()
	m.Metal3Machine.Status.LastUpdated = &now
	return nil
}

// nodeAddresses returns a slice of clusterv1.MachineAddress objects for a
// given Metal3 machine.
//
// The IP addresses are normally derived from the NICs of the BareMetalHost. If
// the metaData secret of the Metal3Machine provides address overrides, see
// addressOverridesFromMetaData, those are used instead. The hostname based
// addresses are always taken from the BareMetalHost, also when the IP addresses
// are overridden.
func (m *MachineManager) nodeAddresses(ctx context.Context, host *bmov1alpha1.BareMetalHost) ([]clusterv1.MachineAddress, error) {
	addrs := []clusterv1.MachineAddress{}

	overrides, err := m.addressOverridesFromMetaData(ctx)
	if err != nil {
		return nil, err
	}

	// If the host is nil or we have no hw details, only the overrides are available.
	if host == nil || host.Status.HardwareDetails == nil {
		return append(addrs, overrides...), nil
	}

	if len(overrides) > 0 {
		addrs = append(addrs, overrides...)
	} else {
		for _, nic := range host.Status.HardwareDetails.NIC {
			address := clusterv1.MachineAddress{
				Type:    clusterv1.MachineInternalIP,
				Address: nic.IP,
			}
			if address.Address == "" {
				continue
			}
			addrs = append(addrs, address)
		}
	}

	if host.Status.HardwareDetails.Hostname != "" {
		addrs = append(addrs, clusterv1.MachineAddress{
			Type:    clusterv1.MachineHostName,
			Address: host.Status.HardwareDetails.Hostname,
		})
		addrs = append(addrs, clusterv1.MachineAddress{
			Type:    clusterv1.MachineInternalDNS,
			Address: host.Status.HardwareDetails.Hostname,
		})
	}

	return addrs, nil
}

// addressOverridesFromMetaData returns the machine addresses configured through
// the metaData secret referenced by the Metal3Machine status. The secret content
// is expected to be a YAML mapping, as rendered by the Metal3Data controller from
// a Metal3DataTemplate, and the optional MetaDataInternalIPKey and
// MetaDataExternalIPKey keys are read from it. The keys are case-sensitive and
// only non-empty string values are used.
//
// The overrides are best effort: no override is returned when the metaData secret
// is not referenced, does not exist yet, holds no metaData, cannot be parsed as a
// YAML mapping or holds values of an unexpected type. Callers fall back to the
// addresses derived from the BareMetalHost in those cases. An error is only
// returned when the secret cannot be read, which is expected to be transient.
func (m *MachineManager) addressOverridesFromMetaData(ctx context.Context) ([]clusterv1.MachineAddress, error) {
	if m.Metal3Machine.Status.MetaData == nil || m.Metal3Machine.Status.MetaData.Name == "" {
		return nil, nil
	}

	// We do not allow cross-namespace references for MetaData, so use the
	// Metal3Machine's own namespace and disregard any namespace on the secret ref.
	secretKey := types.NamespacedName{
		Name:      m.Metal3Machine.Status.MetaData.Name,
		Namespace: m.Metal3Machine.Namespace,
	}

	secret := &corev1.Secret{}
	if err := m.client.Get(ctx, secretKey, secret); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get metaData secret %s: %w", secretKey, err)
	}

	metaDataBytes, ok := secret.Data["metaData"]
	if !ok {
		return nil, nil
	}

	metaData := map[string]any{}
	if err := yaml.Unmarshal(metaDataBytes, &metaData); err != nil {
		// The metaData secret is owned by the user and is not required to be a
		// YAML mapping. Ignore it instead of blocking the reconciliation.
		m.Log.V(VerbosityLevelDebug).Info("Ignoring metaData secret that cannot be parsed as a YAML mapping",
			LogFieldSecretName, secretKey.Name, LogFieldNamespace, secretKey.Namespace,
			LogFieldMetal3Machine, m.Metal3Machine.Name, LogFieldError, err.Error())
		return nil, nil
	}

	// addressOverride returns the address configured under key, if the key is
	// present and holds a non-empty string.
	addressOverride := func(key string) (string, bool) {
		value, found := metaData[key]
		if !found {
			return "", false
		}
		address, ok := value.(string)
		if !ok || address == "" {
			m.Log.V(VerbosityLevelDebug).Info("Ignoring metaData address override that is not a non-empty string",
				LogFieldSecretName, secretKey.Name, LogFieldNamespace, secretKey.Namespace,
				LogFieldMetal3Machine, m.Metal3Machine.Name, LogFieldName, key)
			return "", false
		}
		return address, true
	}

	addrs := []clusterv1.MachineAddress{}
	if internalIP, ok := addressOverride(MetaDataInternalIPKey); ok {
		addrs = append(addrs, clusterv1.MachineAddress{
			Type:    clusterv1.MachineInternalIP,
			Address: internalIP,
		})
	}
	if externalIP, ok := addressOverride(MetaDataExternalIPKey); ok {
		addrs = append(addrs, clusterv1.MachineAddress{
			Type:    clusterv1.MachineExternalIP,
			Address: externalIP,
		})
	}

	return addrs, nil
}

// ClientGetter prototype.
type ClientGetter func(ctx context.Context, c client.Client, cluster *clusterv1.Cluster) (clientcorev1.CoreV1Interface, error)

func (m *MachineManager) setNodeProviderID(ctx context.Context, client clientcorev1.CoreV1Interface, node corev1.Node, providerID string) error {
	oldData, err := json.Marshal(node)
	if err != nil {
		return fmt.Errorf("failed to json.Marshal node: %w", err)
	}

	node.Spec.ProviderID = providerID

	nodeVar := node.DeepCopy()
	newData, err := json.Marshal(*nodeVar)
	if err != nil {
		return fmt.Errorf("failed to json.Marshal node: %w", err)
	}

	patchBytes, err := strategicpatch.CreateTwoWayMergePatch(oldData, newData, corev1.Node{})
	if err != nil {
		return fmt.Errorf("failed to create patch for node %q: %w", node.GetName(), err)
	}
	_, err = client.Nodes().Patch(ctx, nodeVar.Name, types.StrategicMergePatchType, patchBytes, metav1.PatchOptions{})
	if err != nil {
		return fmt.Errorf("unable to update the target node with providerID: %w", err)
	}

	return nil
}

func (m *MachineManager) getMetal3MachineHostnames() []string {
	hostnames := []string{}

	for _, address := range m.Metal3Machine.Status.Addresses {
		if address.Type == clusterv1.MachineHostName {
			hostnames = append(hostnames, address.Address)
		}
	}

	return hostnames
}

// SetProviderID sets the metal3 provider ID on the Metal3Machine.
func (m *MachineManager) SetProviderID(providerID string) {
	m.Log.Info("ProviderID set on the Metal3Machine", "providerID", providerID)
	m.Metal3Machine.Spec.ProviderID = providerID
}

// SetDefaultProviderID sets the ProviderID on this Metal3Machine using the proper format.
func (m *MachineManager) SetDefaultProviderID() error {
	namespace := m.Metal3Machine.GetNamespace()
	m3mName := m.Metal3Machine.GetName()
	bmhName, err := m.getBmhNameFromM3Machine()

	if err != nil {
		return err
	}

	providerID := fmt.Sprintf("metal3://%s/%s/%s", namespace, bmhName, m3mName)
	m.Log.Info("Setting default providerID on the Metal3Machine", "providerID", providerID, "m3mName", m3mName, "bmhName", bmhName)
	m.SetProviderID(providerID)
	return nil
}

// getProviderID returns the ProviderID for this Metal3Machine in proper format.
func (m *MachineManager) getProviderID() (providerID string, err error) {
	namespace := m.Metal3Machine.GetNamespace()
	m3mName := m.Metal3Machine.GetName()
	bmhName, err := m.getBmhNameFromM3Machine()
	if err != nil {
		errMessage := "unable to retrieve BMH name from Metal3Machine"
		m.Log.Info(errMessage)
		err = fmt.Errorf("%s: %w", errMessage, err)
		return
	}
	providerID = fmt.Sprintf("metal3://%s/%s/%s", namespace, bmhName, m3mName)

	return
}

// SetProviderIDFromCloudProviderNode finds a Node by ProviderID and copies that ProviderID to the Metal3Machine.
func (m *MachineManager) SetProviderIDFromCloudProviderNode(ctx context.Context, clientFactory ClientGetter) error {
	m.Log.V(VerbosityLevelTrace).Info("Setting ProviderID from cloud provider node")
	providerID, err := m.getProviderID()
	if err != nil {
		return WithTransientError(err, requeueAfter)
	}

	node, err := m.getNodeByProviderID(ctx, providerID, clientFactory)
	if err != nil {
		errMessage := "error retrieving node, requeuing"
		m.Log.Info(errMessage)
		return WithTransientError(errors.New(errMessage), requeueAfter)
	}

	m.SetProviderID(node.Spec.ProviderID)
	m.SetReadyTrue()
	return nil
}

func (m *MachineManager) NodeWithMatchingProviderIDExists(ctx context.Context, clientFactory ClientGetter) bool {
	m.Log.V(VerbosityLevelTrace).Info("Checking if Node with matching ProviderID exists")
	if !m.Metal3MachineHasProviderID() {
		m.Log.V(VerbosityLevelDebug).Info("Metal3Machine does not have ProviderID")
		return false
	}

	providerID, err := m.getProviderID()
	if err != nil {
		return false
	}

	node, err := m.getNodeByProviderID(ctx, providerID, clientFactory)
	if err != nil {
		errMessage := "error retrieving node, requeuing"
		m.Log.Info(errMessage)
		return false
	}

	m.Log.Info("matching node found", LogFieldNode, node.GetName(), LogFieldProviderID, node.Spec.ProviderID)
	return true
}

// SetProviderIDFromNodeLabel finds a Node by label and sets ProviderID on it.
func (m *MachineManager) SetProviderIDFromNodeLabel(ctx context.Context, clientFactory ClientGetter) (success bool, err error) {
	m.Log.V(VerbosityLevelTrace).Info("Setting ProviderID from Node label")
	corev1Remote, err := clientFactory(ctx, m.client, m.Cluster)
	if err != nil {
		// The workload cluster may not be reachable yet, e.g. when the control
		// plane provider needs the Machine addresses before it can bootstrap it.
		// Fall through to let the controller set the default ProviderID.
		m.Log.Info("unable to create a remote client, skipping ProviderID lookup by Node label",
			LogFieldError, err.Error())
		return false, nil
	}
	bmhUID, err := m.getBmhUIDFromM3Machine(ctx)
	if err != nil {
		errMessage := "unable to retrieve BMH UID from Metal3Machine"
		m.Log.Info(errMessage)
		return false, WithTransientError(errors.New(errMessage), requeueAfter)
	}

	nodeLabel := fmt.Sprintf("%s=%s", ProviderLabelPrefix, bmhUID)
	nodes, countNodesWithLabel, err := m.getNodesWithLabel(ctx, nodeLabel, clientFactory)
	if err != nil {
		// The workload cluster API may not be available yet.
		// Fall through to let the controller set the default ProviderID.
		m.Log.Info("unable to retrieve Nodes, skipping ProviderID lookup by Node label",
			LogFieldLabel, nodeLabel, LogFieldError, err.Error())
		return false, nil
	}
	if countNodesWithLabel == 0 {
		// The Node may not have joined yet, the bootstrap provider does not
		// set the label, or the Node has been deleted manually. Fall through
		// to let the controller set the default ProviderID, so that CAPI can
		// proceed (e.g. populate the Machine addresses) before the Node joins.
		// The ProviderID is set on the Node once it joins, by hostname or by
		// label. TODO: handle a manual deletion case.
		m.Log.Info("no Node found with label, skipping ProviderID lookup by Node label",
			LogFieldLabel, nodeLabel)
		return false, nil
	}
	if countNodesWithLabel > 1 {
		return false, fmt.Errorf("found multiple target nodes with the same label (%s): (%s)", nodeLabel, getNodeNames(nodes.Items))
	}

	providerID, err := m.getProviderID()
	if err != nil {
		errMessage := fmt.Sprintf("unable to retrieve BMH name from Metal3Machine: %v", err)
		m.Log.Info(errMessage)
		return false, WithTransientError(errors.New(errMessage), requeueAfter)
	}

	if countNodesWithLabel == 1 {
		node := nodes.Items[0]
		providerIDOnNode := node.Spec.ProviderID
		if providerIDOnNode == "" {
			// By default we use the new format, if not set on the node.
			m.SetProviderID(providerID)
			m.SetReadyTrue()
			err = m.setNodeProviderID(ctx, corev1Remote, node, providerID)

			if err != nil {
				return false, err
			}

			return true, nil
		}

		if providerIDOnNode == providerID {
			m.SetProviderID(providerID)
			m.SetReadyTrue()
			return true, nil
		}

		m.Log.Info("node using unsupported providerID format", LogFieldNode, node.GetName(),
			LogFieldProviderID, providerIDOnNode, "expectedProviderID", providerID)
		return false, fmt.Errorf("node %s using unsupported providerID format: got %q, expected %q",
			node.GetName(), providerIDOnNode, providerID)
	}

	return false, nil
}

func (m *MachineManager) Metal3MachineHasProviderID() bool {
	return m.Metal3Machine.Spec.ProviderID != ""
}

func (m *MachineManager) SetReadyTrue() {
	m.Metal3Machine.Status.Initialization.Provisioned = ptr.To(true)
}

// SetMetal3DataReadyConditionTrue marks Metal3Data Ready conditions to True
// for both deprecated v1beta1 and v1beta2 conditions on the Metal3Machine.
func (m *MachineManager) SetMetal3DataReadyConditionTrue(reason string) {
	deprecatedv1beta1conditions.MarkTrue(m.Metal3Machine, infrav1.Metal3DataReadyV1Beta1Condition)
	conditions.Set(m.Metal3Machine, metav1.Condition{
		Type:   infrav1.Metal3DataReadyCondition,
		Status: metav1.ConditionTrue,
		Reason: reason,
	})
}

// findOwnerRefFromList finds OwnerRef to this Metal3Machine.
func findOwnerRefFromList(refList []metav1.OwnerReference, objType metav1.TypeMeta,
	objMeta metav1.ObjectMeta,
) error {
	for _, curOwnerRef := range refList {
		aGV, err := schema.ParseGroupVersion(curOwnerRef.APIVersion)
		if err != nil {
			return err
		}

		bGV, err := schema.ParseGroupVersion(objType.APIVersion)
		if err != nil {
			return err
		}
		// not matching on UID since when pivoting it might change.
		// Not matching on API version as this might change.
		if curOwnerRef.Name == objMeta.Name &&
			curOwnerRef.Kind == objType.Kind &&
			aGV.Group == bGV.Group {
			return nil
		}
	}
	return &NotFoundError{}
}

// AssociateM3Metadata associates metal3Data object to metal3Machine, if it
// does not find Metal3DataClaim it creates one with ownerReference.
func (m *MachineManager) AssociateM3Metadata(ctx context.Context) error {
	m.Log.V(VerbosityLevelTrace).Info("Associating M3Metadata with Metal3Machine",
		LogFieldMetal3Machine, m.Metal3Machine.Name)
	// If the secrets were provided by the user, use them after enforcing
	// same-namespace constraint to prevent cross-namespace secret disclosure.
	if m.Metal3Machine.Spec.MetaData != nil {
		if m.Metal3Machine.Spec.MetaData.Namespace != "" && m.Metal3Machine.Spec.MetaData.Namespace != m.Metal3Machine.Namespace {
			return fmt.Errorf("cross-namespace secret reference is not allowed for metaData (namespace %q does not match %q)",
				m.Metal3Machine.Spec.MetaData.Namespace, m.Metal3Machine.Namespace)
		}
		m.Metal3Machine.Status.MetaData = m.Metal3Machine.Spec.MetaData
	}
	if m.Metal3Machine.Spec.NetworkData != nil {
		if m.Metal3Machine.Spec.NetworkData.Namespace != "" && m.Metal3Machine.Spec.NetworkData.Namespace != m.Metal3Machine.Namespace {
			return fmt.Errorf("cross-namespace secret reference is not allowed for networkData (namespace %q does not match %q)",
				m.Metal3Machine.Spec.NetworkData.Namespace, m.Metal3Machine.Namespace)
		}
		m.Metal3Machine.Status.NetworkData = m.Metal3Machine.Spec.NetworkData
	}

	// If we have RenderedData set already, it means that the metadata secrets
	// are already generated.
	if m.Metal3Machine.Status.RenderedData != nil {
		return nil
	}

	if m.Metal3Machine.Spec.DataTemplate == nil {
		return nil
	}
	if m.Metal3Machine.Spec.DataTemplate.Namespace == "" {
		m.Metal3Machine.Spec.DataTemplate.Namespace = m.Metal3Machine.Namespace
	}
	_, err := fetchM3DataClaim(ctx, m.client, m.Log,
		m.Metal3Machine.Name, m.Metal3Machine.Namespace,
	)
	if err != nil {
		var reconcileError ReconcileError
		if !(errors.As(err, &reconcileError) && reconcileError.IsTransient()) {
			return err
		}
	} else {
		return nil
	}

	dataClaim := &infrav1.Metal3DataClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      m.Metal3Machine.Name,
			Namespace: m.Metal3Machine.Namespace,
			Finalizers: []string{
				infrav1.MachineFinalizer,
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: m.Metal3Machine.APIVersion,
					Kind:       m.Metal3Machine.Kind,
					Name:       m.Metal3Machine.Name,
					UID:        m.Metal3Machine.UID,
					Controller: ptr.To(true),
				},
			},
			Labels: m.Metal3Machine.Labels,
		},
		Spec: infrav1.Metal3DataClaimSpec{
			Template: m.Metal3Machine.Spec.DataTemplate,
		},
	}

	err = createObject(ctx, m.client, dataClaim)
	if err != nil {
		return err
	}
	return nil
}

// WaitForM3Metadata fetches the metal3Data and checks if it is ready.
func (m *MachineManager) WaitForM3Metadata(ctx context.Context) error {
	// If we do not have RenderedData set yet, try to find it in
	// Metal3DataTemplate. If it is not there yet, it means that the reconciliation
	// of Metal3DataTemplate did not yet complete, requeue.
	if m.Metal3Machine.Status.RenderedData == nil {
		if m.Metal3Machine.Spec.DataTemplate == nil {
			return nil
		}
		if m.Metal3Machine.Spec.DataTemplate.Namespace == "" {
			m.Metal3Machine.Spec.DataTemplate.Namespace = m.Metal3Machine.Namespace
		}
		metal3DataClaim, err := fetchM3DataClaim(ctx, m.client, m.Log,
			m.Metal3Machine.Name, m.Metal3Machine.Namespace,
		)
		if err != nil {
			return err
		}
		if metal3DataClaim == nil {
			return WithTransientError(errors.New("metal3DataClaim is empty, requeuing"), requeueAfter)
		}

		if metal3DataClaim.Status.RenderedData != nil &&
			metal3DataClaim.Status.RenderedData.Name != "" {
			m.Metal3Machine.Status.RenderedData = metal3DataClaim.Status.RenderedData
		} else {
			return WithTransientError(errors.New("waiting for Metal3DataTemplate to be available"), requeueAfter)
		}
	}

	// Fetch the Metal3Data.
	metal3Data, err := fetchM3Data(ctx, m.client, m.Log,
		m.Metal3Machine.Status.RenderedData.Name, m.Metal3Machine.Namespace,
	)
	if err != nil {
		return err
	}
	if metal3Data == nil {
		return errors.New("unexpected nil rendered data")
	}

	// If it is not ready yet, wait.
	if metal3Data.Status.Ready == nil || !*metal3Data.Status.Ready {
		errMessage := "waiting for Metal3Data to become ready"
		m.Log.Info(errMessage)
		m.SetV1Beta1ConditionToFalse(infrav1.Metal3DataReadyV1Beta1Condition, infrav1.WaitingForMetal3DataV1Beta1Reason, clusterv1.ConditionSeverityInfo, "")
		m.SetCondition(infrav1.Metal3DataReadyCondition, metav1.ConditionFalse, infrav1.WaitingForMetal3DataReason, "")

		// Secret generation not ready
		return WithTransientError(errors.New(errMessage), requeueAfter)
	}

	// At this point, Metal3Data is ready
	m.Log.Info("Metal3data is ready")
	m.SetV1Beta1ConditionToTrue(infrav1.Metal3DataReadyV1Beta1Condition)
	m.SetCondition(infrav1.Metal3DataReadyCondition, metav1.ConditionTrue, infrav1.Metal3DataSecretsReadyReason, "")

	// Get the secrets if given in Metal3Data and not already set.
	if m.Metal3Machine.Status.MetaData == nil &&
		metal3Data.Spec.MetaData != nil {
		if metal3Data.Spec.MetaData.Name != "" {
			m.Metal3Machine.Status.MetaData = &corev1.SecretReference{
				Name:      metal3Data.Spec.MetaData.Name,
				Namespace: metal3Data.Namespace,
			}
		}
	}

	if m.Metal3Machine.Status.NetworkData == nil &&
		metal3Data.Spec.NetworkData != nil {
		if metal3Data.Spec.NetworkData.Name != "" {
			m.Metal3Machine.Status.NetworkData = &corev1.SecretReference{
				Name:      metal3Data.Spec.NetworkData.Name,
				Namespace: metal3Data.Namespace,
			}
		}
	}

	return nil
}

// DissociateM3Metadata removes machine from OwnerReferences of meta3DataTemplate, on failure requeue.
func (m *MachineManager) DissociateM3Metadata(ctx context.Context) error {
	m.Log.V(VerbosityLevelTrace).Info("Dissociating M3Metadata from Metal3Machine",
		LogFieldMetal3Machine, m.Metal3Machine.Name)
	if m.Metal3Machine.Status.MetaData != nil && m.Metal3Machine.Spec.MetaData == nil {
		m.Metal3Machine.Status.MetaData = nil
	}

	if m.Metal3Machine.Status.NetworkData != nil && m.Metal3Machine.Spec.NetworkData == nil {
		m.Metal3Machine.Status.NetworkData = nil
	}

	m.Metal3Machine.Status.RenderedData = nil

	// Get the Metal3DataClaim object.
	metal3DataClaim, err := fetchM3DataClaim(ctx, m.client, m.Log,
		m.Metal3Machine.Name, m.Metal3Machine.Namespace,
	)
	if err != nil {
		var reconcileError ReconcileError
		if !(errors.As(err, &reconcileError) && reconcileError.IsTransient()) {
			return err
		}
		m.Log.Error(errors.New("related claim can't be retrieved because of unknown error"), "unknown error", LogFieldMetal3Machine, m.Metal3Machine.Name)
		return nil
	}
	if metal3DataClaim == nil {
		m.Log.Info("Related Metal3DataClaim is nil!", LogFieldMetal3Machine, m.Metal3Machine.Name)
		return nil
	}

	controllerutil.RemoveFinalizer(metal3DataClaim, infrav1.MachineFinalizer)
	err = updateObject(ctx, m.client, metal3DataClaim)
	if err != nil && !apierrors.IsNotFound(err) {
		m.Log.Info("Unable to remove finalizers from Metal3DataClaim", LogFieldMetal3DataClaim, metal3DataClaim.Name)
		return err
	}
	m.Log.Info("Finalizers successfully removed. Initiate deletion of related claim.", LogFieldMetal3DataClaim, metal3DataClaim.Name)
	return deleteObject(ctx, m.client, metal3DataClaim)
}

// getControlPlaneName retrieves the ControlPlane object corresponding to the CAPI machine.
func (m *MachineManager) getControlPlaneName(_ context.Context) (string, error) {
	m.Log.Info("Fetching ControlPlane name")
	if m.Machine == nil {
		return "", errors.New("could not find corresponding machine object")
	}
	if m.Machine.ObjectMeta.OwnerReferences == nil {
		return "", errors.New("machine owner reference is not populated")
	}
	for _, mOwnerRef := range m.Machine.ObjectMeta.OwnerReferences {
		aGV, err := schema.ParseGroupVersion(mOwnerRef.APIVersion)
		if err != nil {
			return "", errors.New("failed to parse the group and version")
		}
		if aGV.Group != controlplanev1.GroupVersion.Group {
			continue
		}
		// adding prefix to ControlPlane name in order to be able to differentiate
		// ControlPlane and MachineDeployment in case they have the same names set in the cluster.
		m.Log.Info("Fetched ControlPlane name", "controlPlane", "cp-"+mOwnerRef.Name)
		return "cp-" + mOwnerRef.Name, nil
	}
	return "", errors.New("controlPlane name is not found")
}

// getMachineDeploymentName retrieves the MachineDeployment object name corresponding to the MachineSet.
func (m *MachineManager) getMachineDeploymentName(ctx context.Context) (string, error) {
	m.Log.Info("Fetching MachineDeployment name")
	machineSet, err := m.getMachineSet(ctx)
	if err != nil {
		return "", err
	}
	if machineSet == nil {
		return "", errors.New("machineSet is not accessible")
	}
	objRef := m.getMachineDeploymentRef(machineSet)
	if objRef == nil {
		return "", errors.New("machine deployment not mentioned in owner reference")
	}
	return "md-" + objRef.Name, nil
}

// getMachineSet retrieves the MachineSet object corresponding to the CAPI machine.
func (m *MachineManager) getMachineSet(ctx context.Context) (*clusterv1.MachineSet, error) {
	if m.Machine == nil {
		return nil, nil //nolint:nilnil
	}
	for _, mOwnerRef := range m.Machine.ObjectMeta.OwnerReferences {
		if mOwnerRef.Kind != "MachineSet" {
			continue
		}
		gv, err := schema.ParseGroupVersion(mOwnerRef.APIVersion)
		if err != nil {
			m.Log.Error(err, "Machine has an owner with unparsable apiversion")
			continue
		}
		if gv.Group != clusterv1.GroupVersion.Group {
			continue
		}
		key := client.ObjectKey{Name: mOwnerRef.Name, Namespace: m.Machine.Namespace}
		mSet := &clusterv1.MachineSet{}
		if err := m.client.Get(ctx, key, mSet); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, nil //nolint:nilnil
			}
			return nil, err
		}
		if mOwnerRef.UID != "" && mSet.UID != mOwnerRef.UID {
			m.Log.Info("MachineSet UID does not match Machine owner reference UID", LogFieldMachineSet, mSet.Name, "machineSetUID", mSet.UID, "ownerRefUID", mOwnerRef.UID)
			return nil, nil //nolint:nilnil
		}
		return mSet, nil
	}
	return nil, nil //nolint:nilnil
}

// getMachineDeploymentRef retrieves a reference to the MachineDeployment from a MachineSet resource.
func (m *MachineManager) getMachineDeploymentRef(machineSet *clusterv1.MachineSet) *corev1.ObjectReference {
	for _, owner := range machineSet.OwnerReferences {
		if owner.Kind != "MachineDeployment" {
			continue
		}
		gv, err := schema.ParseGroupVersion(owner.APIVersion)
		if err != nil {
			continue
		}
		if gv.Group != clusterv1.GroupVersion.Group {
			continue
		}
		return &corev1.ObjectReference{
			APIVersion: owner.APIVersion,
			Kind:       owner.Kind,
			Name:       owner.Name,
			Namespace:  machineSet.Namespace,
		}
	}
	return nil
}

func (m *MachineManager) getControlPlaneReference() *corev1.ObjectReference {
	m.Log.Info("Fetching ControlPlane name")
	if m.Machine == nil {
		return nil
	}
	if m.Machine.ObjectMeta.OwnerReferences == nil {
		return nil
	}
	for _, mOwnerRef := range m.Machine.ObjectMeta.OwnerReferences {
		aGV, err := schema.ParseGroupVersion(mOwnerRef.APIVersion)
		if err != nil {
			m.Log.Error(err, "Found an unparsable APIVersion in owners", "apiVersion", mOwnerRef.APIVersion)
			continue
		}
		if aGV.Group != controlplanev1.GroupVersion.Group {
			continue
		}
		// adding prefix to ControlPlane name in order to be able to differentiate
		// ControlPlane and MachineDeployment in case they have the same names set in the cluster.
		m.Log.Info("Fetched ControlPlane name", "controlPlane", "cp-"+mOwnerRef.Name)
		objRef := corev1.ObjectReference{
			Namespace:  m.Machine.Namespace,
			Name:       mOwnerRef.Name,
			Kind:       mOwnerRef.Kind,
			APIVersion: mOwnerRef.APIVersion,
		}
		return &objRef
	}
	return nil
}

// getMetal3MachineTemplate retrieves the Metal3MachineTemplate object from Metal3Machine
// by traversing through the CAPI machine and its owner references.
func (m *MachineManager) getMetal3MachineTemplate(ctx context.Context) (*infrav1.Metal3MachineTemplate, error) {
	m.Log.Info("Fetching Metal3MachineTemplate")
	if m.Machine == nil {
		return nil, errors.New("could not find corresponding machine object")
	}
	// Check if this is a worker machine first.
	if !m.isControlPlane() {
		// This is a worker machine, get MachineSet first.
		machineSet, err := m.getMachineSet(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to get MachineSet: %w", err)
		}
		if machineSet == nil {
			m.Log.Info("Access to MachineSet permanently deleted")
			return nil, nil //nolint:nilnil
		}
		// Get Metal3MachineTemplate from MachineSet.
		m3mt := &infrav1.Metal3MachineTemplate{}
		m3mtKey := client.ObjectKey{
			Name:      machineSet.Spec.Template.Spec.InfrastructureRef.Name,
			Namespace: machineSet.Namespace,
		}
		if err := m.client.Get(ctx, m3mtKey, m3mt); err != nil {
			if apierrors.IsNotFound(err) {
				m.Log.Info("Cannot find machine template", LogFieldMetal3MachineTemplate, machineSet.Spec.Template.Spec.InfrastructureRef.Name)
				return nil, nil //nolint:nilnil
			}
			return nil, fmt.Errorf("failed to get Metal3MachineTemplate from MachineSet: %w", err)
		}
		m.Log.Info("Fetched Metal3MachineTemplate from MachineSet", "metal3MachineTemplate", m3mt.Name)
		return m3mt, nil
	}

	// This is a control plane machine. Get the controlPlane resource from the cluster and
	// extract the infra template ref at spec.machineTemplate.spec.infrastructureRef.
	// We use unstructured to support any control plane provider, not just KubeadmControlPlane,
	// following the same pattern CAPI uses for all infra providers.
	objRef := m.getControlPlaneReference()
	// If the path to the control-plane is broken. It probably means the cluster is
	// being deleted. Anyway, this will not change.
	if objRef == nil {
		return nil, nil //nolint:nilnil
	}

	// Fetch the owner object as unstructured to support any control plane provider.
	cpObj := &unstructured.Unstructured{}
	cpObj.SetAPIVersion(objRef.APIVersion)
	cpObj.SetKind(objRef.Kind)
	cpKey := client.ObjectKey{
		Name:      objRef.Name,
		Namespace: objRef.Namespace,
	}
	if err := m.client.Get(ctx, cpKey, cpObj); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil //nolint:nilnil
		}
		return nil, fmt.Errorf("failed to get controlPlane object %s %s: %w", objRef.Kind, objRef.Name, err)
	}

	// According to CAPI contract control plane providers must expose the infra template ref at
	// spec.machineTemplate.spec.infrastructureRef. If not present, this owner is
	// not a control plane provider - skip it.
	m3mtName, found, err := unstructured.NestedString(cpObj.Object, "spec", "machineTemplate", "spec", "infrastructureRef", "name")
	if err != nil || !found || m3mtName == "" {
		// Impossible to recover. We must assume the control-plane is definitively non reachable.
		return nil, nil //nolint:nilnil,nilerr
	}

	// Get Metal3MachineTemplate.
	m3mt := &infrav1.Metal3MachineTemplate{}
	m3mtKey := client.ObjectKey{
		Name:      m3mtName,
		Namespace: m.Machine.Namespace,
	}
	if err := m.client.Get(ctx, m3mtKey, m3mt); err != nil {
		if apierrors.IsNotFound(err) {
			m.Log.Info("Warning: cannot find machine template", LogFieldMetal3MachineTemplate, m3mtName, "namespace", m.Machine.Namespace)
			return nil, nil //nolint:nilnil
		}
		return nil, fmt.Errorf("failed to get Metal3MachineTemplate from control plane %s: %w", objRef.Kind, err)
	}
	m.Log.Info("Fetched Metal3MachineTemplate from control plane", "Kind", objRef.Kind, LogFieldMetal3MachineTemplate, m3mt.Name)
	return m3mt, nil
}

// getBmhNameFromM3Machine retrieves bmhName from m3m annotations.
func (m *MachineManager) getBmhNameFromM3Machine() (string, error) {
	annotationValue := m.Metal3Machine.ObjectMeta.GetAnnotations()[HostAnnotation]
	valueParts := strings.Split(annotationValue, "/")
	//nolint:mnd
	if (len(valueParts) < 2) || (valueParts[0] != m.Metal3Machine.GetNamespace()) {
		return "", fmt.Errorf("unable to retrieve bmh name from metal3machine %s using annotation: %s",
			m.Metal3Machine.GetName(), annotationValue)
	}
	return valueParts[1], nil
}

// getBmhUIDFromM3Machine retrieves bmhUID from m3m.
func (m *MachineManager) getBmhUIDFromM3Machine(ctx context.Context) (string, error) {
	host, err := getHost(ctx, m.Metal3Machine, m.client, m.Log)
	if err != nil || host == nil {
		return "", fmt.Errorf("failed to get BaremetalHost for metal3machine %s", m.Metal3Machine.GetName())
	}
	if host.UID == "" {
		return "", errors.New("missing BaremetalHost UID")
	}
	return string(host.UID), nil
}

// getNodesWithLabel gets kubernetes nodes with a given label.
func (m *MachineManager) getNodesWithLabel(ctx context.Context, nodeLabel string, clientFactory ClientGetter) (*corev1.NodeList, int, error) {
	corev1Remote, err := clientFactory(ctx, m.client, m.Cluster)
	if err != nil {
		return nil, 0, fmt.Errorf("error creating a remote client: %w", err)
	}
	filter := metav1.ListOptions{
		LabelSelector: nodeLabel,
	}

	nodes, err := corev1Remote.Nodes().List(ctx, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("error retrieving nodes with label %s: %w", nodeLabel, err)
	}

	nodesCount := 0
	if nodes != nil {
		nodesCount = len(nodes.Items)
	}
	return nodes, nodesCount, nil
}

// SetNodeProviderIDByHostname finds a Node whose hostname matches at least one of the Metal3Machine's hostnames and sets a ProviderID on it.
func (m *MachineManager) SetNodeProviderIDByHostname(ctx context.Context, clientFactory ClientGetter) error {
	m.Log.V(VerbosityLevelTrace).Info("Setting Node ProviderID by hostname",
		LogFieldMetal3Machine, m.Metal3Machine.Name)
	corev1Remote, err := clientFactory(ctx, m.client, m.Cluster)
	if err != nil {
		// The workload cluster may not be reachable yet, keep retrying until
		// the Node has joined and got the ProviderID.
		errMessage := "error creating a remote client"
		m.Log.Info(errMessage, LogFieldError, err.Error())
		return WithTransientError(fmt.Errorf("%s: %w", errMessage, err), requeueAfter)
	}

	metal3MachineHostnames := m.getMetal3MachineHostnames()

	if len(metal3MachineHostnames) == 0 {
		errMessage := "metal3Data Secret not ready"
		m.Log.Info(errMessage)
		return WithTransientError(errors.New(errMessage), requeueAfter)
	}

	nodes, err := corev1Remote.Nodes().List(ctx, metav1.ListOptions{})

	if err != nil {
		m.Log.Error(err, "error while retrieving nodes")
		return WithTransientError(err, requeueAfter)
	}

	if len(nodes.Items) == 0 {
		errMessage := "no Nodes found"
		m.Log.Info(errMessage)
		return WithTransientError(errors.New(errMessage), requeueAfter)
	}

	matchingNodes := []corev1.Node{}

	for _, node := range nodes.Items {
		hostnameLabel, ok := node.GetLabels()["kubernetes.io/hostname"]
		if !ok {
			continue
		}

		if slices.Contains(metal3MachineHostnames, hostnameLabel) {
			matchingNodes = append(matchingNodes, node)
		}
	}

	if len(matchingNodes) == 0 {
		errMessage := "no nodes matching hostnames: " + strings.Join(metal3MachineHostnames, ", ")
		m.Log.Info(errMessage)
		return WithTransientError(errors.New(errMessage), requeueAfter)
	}

	if len(matchingNodes) > 1 {
		errMessage := "multiple nodes matching hostnames: " + strings.Join(metal3MachineHostnames, ", ")
		m.Log.Info(errMessage)
		return WithTransientError(errors.New(errMessage), requeueAfter)
	}

	node := matchingNodes[0]

	m.Log.Info("found a node, setting provider id on it", LogFieldNode, node.Name)

	err = m.setNodeProviderID(ctx, corev1Remote, node, m.Metal3Machine.Spec.ProviderID)

	if err != nil {
		return fmt.Errorf("unable to update the target node with providerID: %w", err)
	}

	m.Log.Info("node updated with provider id")
	return nil
}

func (m *MachineManager) getNodeByProviderID(ctx context.Context, providerID string, clientFactory ClientGetter) (corev1.Node, error) {
	corev1Remote, err := clientFactory(ctx, m.client, m.Cluster)
	if err != nil {
		return corev1.Node{}, fmt.Errorf("error creating a remote client: %w", err)
	}

	filter := metav1.ListOptions{}
	nodes, err := corev1Remote.Nodes().List(ctx, filter)
	if err != nil {
		m.Log.Error(err, "error while retrieving nodes")
		return corev1.Node{}, err
	}

	// kubernetes nodes with their providerID and name fields set
	validNodes := make(map[string][]corev1.Node)
	matchingNodeProviderID := ""
	for _, node := range nodes.Items {
		providerIDOnNode := node.Spec.ProviderID
		if providerIDOnNode == "" {
			m.Log.Info("no providerID value found on node", LogFieldNode, node.GetName())
		} else if providerIDOnNode == providerID {
			matchingNodeProviderID = providerID
		} else {
			m.Log.Info("The node does not match expected providerID. Considering other nodes ", LogFieldNode, node.GetName(), LogFieldProviderID, providerIDOnNode)
		}
		if providerIDOnNode != "" && node.GetName() != "" {
			validNodes[providerIDOnNode] = append(validNodes[providerIDOnNode], node)
		}
	}
	err = m.duplicateProviderIDsExist(validNodes, providerID)
	if err != nil {
		// There are, at least, two nodes. Details are in err
		return corev1.Node{}, err
	}

	if matchingNodeProviderID != "" {
		nodes := validNodes[matchingNodeProviderID]
		return nodes[0], nil
	}

	return corev1.Node{}, errors.New("unable to find node with matching ProviderID")
}

func getNodeNames(nodes []corev1.Node) string {
	names := make([]string, 0, len(nodes))

	for _, node := range nodes {
		names = append(names, node.GetName())
	}

	return strings.Join(names, ", ")
}

// duplicateProviderIDsExist determines if a providerID is already in use by other nodes.
func (m *MachineManager) duplicateProviderIDsExist(validNodes map[string][]corev1.Node, providerID string) error {
	duplicateUsageCounter := 0
	var duplicateNodes []corev1.Node
	// Check if any node has metal3://<namespace>/<bmh>/ as a beginning of providerID
	providerIDMatch := providerID[:strings.LastIndex(providerID, "/")+1]
	for nodeProviderID, nodes := range validNodes {
		// verify if the same providerId is not consumed twice.
		// The check below prevents such double providerID consumptions.
		if strings.Contains(nodeProviderID, providerIDMatch) {
			duplicateUsageCounter++
			duplicateNodes = append(duplicateNodes, nodes...)
		}
		// duplicates due to the same, at least, two instances proper OR unknown formats being used in multiple nodes.
		if len(nodes) > 1 {
			matchingNodes := getNodeNames(nodes)
			errMessage := fmt.Sprintf("providerID %s is in use by multiple nodes: (%s)", nodeProviderID, matchingNodes)
			m.Log.Info(errMessage)
			return errors.New(errMessage)
		}
	}
	// duplicates due to providerID being used by multiple nodes.
	if duplicateUsageCounter > 1 {
		duplicateNodesNames := getNodeNames(duplicateNodes)
		errMessage := fmt.Sprintf("providerID (%s) cannot be used at the same time by node: (%s)", providerID, duplicateNodesNames)
		m.Log.Info(errMessage)
		return errors.New(errMessage)
	}
	return nil
}

// Picks host from list of available hosts. If failureDomain is set, chooses
// from hosts in that failureDomain. When none is available in the
// failureDomain, it either falls back to all available hosts
// (EnableFailureDomainFallback == true and the machine's dataTemplate is not
// mapped to its failure domain) or returns nil so that the caller requeues
// (EnableFailureDomainFallback == false, or failureDomainMapped == true).
func (m *MachineManager) pickHost(availableHosts []*bmov1alpha1.BareMetalHost) (*bmov1alpha1.BareMetalHost, error) {
	var chosenHost *bmov1alpha1.BareMetalHost
	var availableHostsInFailureDomain []*bmov1alpha1.BareMetalHost

	// When failureDomain is set, create a list from available hosts in failureDomain
	if m.Metal3Machine.Spec.FailureDomain != "" {
		labelSelector := labels.NewSelector()
		var reqs labels.Requirements
		var r *labels.Requirement
		r, err := labels.NewRequirement(FailureDomainLabelName, selection.Equals, []string{m.Metal3Machine.Spec.FailureDomain})

		if err != nil {
			m.Log.Error(err, "Failed to create FailureDomain MatchLabel requirement, not choosing host")
			return nil, err
		}
		reqs = append(reqs, *r)
		labelSelector = labelSelector.Add(reqs...)

		for _, host := range availableHosts {
			if labelSelector.Matches(labels.Set(host.ObjectMeta.Labels)) {
				availableHostsInFailureDomain = append(availableHostsInFailureDomain, host)
			}
		}
		if len(availableHostsInFailureDomain) == 0 {
			if m.mustStayInFailureDomain() {
				m.Log.Info("No available hosts in FailureDomain and fallback is not allowed, not choosing host",
					LogFieldFailureDomain, m.Metal3Machine.Spec.FailureDomain)
				return nil, nil //nolint:nilnil // nil host means none in the failure domain, the caller requeues
			}
			m.Log.Info("No available hosts in FailureDomain, choosing from other available hosts", LogFieldFailureDomain, m.Metal3Machine.Spec.FailureDomain)
		}
	}

	if len(availableHostsInFailureDomain) > 0 {
		rHost, _ := rand.Int(rand.Reader, big.NewInt(int64(len(availableHostsInFailureDomain))))
		randomHost := rHost.Int64()
		chosenHost = availableHostsInFailureDomain[randomHost]
	} else {
		rHost, _ := rand.Int(rand.Reader, big.NewInt(int64(len(availableHosts))))
		randomHost := rHost.Int64()
		chosenHost = availableHosts[randomHost]
	}

	return chosenHost, nil
}
