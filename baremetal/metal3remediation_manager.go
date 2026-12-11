/*
Copyright 2020 The Kubernetes Authors.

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
	"time"

	"github.com/go-logr/logr"
	bmov1alpha1 "github.com/metal3-io/baremetal-operator/apis/metal3.io/v1alpha1"
	infrav1 "github.com/metal3-io/cluster-api-provider-metal3/api/v1beta2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	v1 "k8s.io/client-go/kubernetes/typed/core/v1"
	storagev1client "k8s.io/client-go/kubernetes/typed/storage/v1"
	"k8s.io/client-go/tools/cache"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util"
	"sigs.k8s.io/cluster-api/util/conditions"
	deprecatedv1beta1conditions "sigs.k8s.io/cluster-api/util/conditions/deprecated/v1beta1"
	"sigs.k8s.io/cluster-api/util/patch"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	// PowerOffAnnotationPrefix is the prefix of the BareMetalHost reboot
	// annotation used by the remediation controller to hold a host powered off.
	// The full key is suffixed with the Metal3Remediation UID.
	PowerOffAnnotationPrefix        = "reboot.metal3.io/metal3-remediation-"
	powerOffAnnotation              = PowerOffAnnotationPrefix + "%s"
	nodeAnnotationsBackupAnnotation = "remediation.metal3.io/node-annotations-backup"
	nodeLabelsBackupAnnotation      = "remediation.metal3.io/node-labels-backup"
	defaultTimeout                  = int32(600)
)

// RemediationManagerInterface is an interface for a RemediationManager.
type RemediationManagerInterface interface {
	SetFinalizer()
	UnsetFinalizer()
	HasFinalizer() bool
	TimeToRemediate(timeoutSeconds int32) (bool, time.Duration)
	SetPowerOffAnnotation(ctx context.Context) error
	RemovePowerOffAnnotation(ctx context.Context) error
	IsPowerOffRequested(ctx context.Context) (bool, error)
	IsPoweredOn(ctx context.Context) (bool, error)
	SetUnhealthyAnnotation(ctx context.Context) error
	GetUnhealthyHost(ctx context.Context) (*bmov1alpha1.BareMetalHost, *patch.Helper, error)
	OnlineStatus(host *bmov1alpha1.BareMetalHost) bool
	GetRemediationType() infrav1.RemediationType
	RetryLimitIsSet() bool
	HasReachRetryLimit() bool
	SetRemediationPhase(phase string)
	GetRemediationPhase() string
	GetLastRemediatedTime() *metav1.Time
	SetLastRemediationTime(remediationTime *metav1.Time)
	GetTimeoutSeconds() int32
	IncreaseRetryCount()
	SetOwnerRemediatedConditionNew(ctx context.Context) error
	GetCapiMachine(ctx context.Context) (*clusterv1.Machine, error)
	GetNode(ctx context.Context, clusterClient v1.CoreV1Interface) (*corev1.Node, error)
	UpdateNode(ctx context.Context, clusterClient v1.CoreV1Interface, node *corev1.Node) error
	DeleteNode(ctx context.Context, clusterClient v1.CoreV1Interface, node *corev1.Node) error
	GetClusterClient(ctx context.Context) (v1.CoreV1Interface, error)
	SetNodeBackupAnnotations(annotations string, labels string) bool
	GetNodeBackupAnnotations() (annotations, labels string)
	RemoveNodeBackupAnnotations()
	AddOutOfServiceTaint(ctx context.Context, clusterClient v1.CoreV1Interface, node *corev1.Node) error
	RemoveOutOfServiceTaint(ctx context.Context, clusterClient v1.CoreV1Interface, node *corev1.Node) error
	HasOutOfServiceTaint(node *corev1.Node) bool
	IsNodeDrained(ctx context.Context, clusterClient v1.CoreV1Interface, node *corev1.Node) bool
}

var outOfServiceTaint = &corev1.Taint{
	Key:    "node.kubernetes.io/out-of-service",
	Value:  "nodeshutdown",
	Effect: corev1.TaintEffectNoExecute,
}

// StorageClientGetter returns a storage client for the workload cluster.
type StorageClientGetter func(ctx context.Context, c client.Client, cluster *clusterv1.Cluster) (storagev1client.StorageV1Interface, error)

// RemediationManager is responsible for performing remediation reconciliation.
type RemediationManager struct {
	Client              client.Client
	CapiClientGetter    ClientGetter
	StorageClientGetter StorageClientGetter
	Metal3Remediation   *infrav1.Metal3Remediation
	Metal3Machine       *infrav1.Metal3Machine
	Machine             *clusterv1.Machine
	Log                 logr.Logger
}

// enforce implementation of interface.
var _ RemediationManagerInterface = &RemediationManager{}

// NewRemediationManager returns a new helper for managing a Metal3Remediation object.
func NewRemediationManager(client client.Client, capiClientGetter ClientGetter,
	storageClientGetter StorageClientGetter,
	metal3remediation *infrav1.Metal3Remediation, metal3Machine *infrav1.Metal3Machine, machine *clusterv1.Machine,
	remediationLog logr.Logger) (*RemediationManager, error) {
	return &RemediationManager{
		Client:              client,
		CapiClientGetter:    capiClientGetter,
		StorageClientGetter: storageClientGetter,
		Metal3Remediation:   metal3remediation,
		Metal3Machine:       metal3Machine,
		Machine:             machine,
		Log:                 remediationLog,
	}, nil
}

// SetFinalizer sets finalizer. Return if it was set.
func (r *RemediationManager) SetFinalizer() {
	r.Log.V(VerbosityLevelTrace).Info("Adding finalizer to Metal3Remediation",
		LogFieldMetal3Remediation, r.Metal3Remediation.Name)
	controllerutil.AddFinalizer(r.Metal3Remediation, infrav1.RemediationFinalizer)
}

// UnsetFinalizer unsets finalizer.
func (r *RemediationManager) UnsetFinalizer() {
	r.Log.V(VerbosityLevelTrace).Info("Removing finalizer from Metal3Remediation",
		LogFieldMetal3Remediation, r.Metal3Remediation.Name)
	controllerutil.RemoveFinalizer(r.Metal3Remediation, infrav1.RemediationFinalizer)
}

// HasFinalizer returns if finalizer is set.
func (r *RemediationManager) HasFinalizer() bool {
	return controllerutil.ContainsFinalizer(r.Metal3Remediation, infrav1.RemediationFinalizer)
}

// TimeToRemediate checks if it is time to execute a next remediation step
// and returns seconds to next remediation time.
func (r *RemediationManager) TimeToRemediate(timeoutSeconds int32) (bool, time.Duration) {
	var timeout time.Duration
	if timeoutSeconds != 0 {
		timeout = time.Duration(timeoutSeconds) * time.Second
	}
	r.Log.V(VerbosityLevelTrace).Info("Checking if time to remediate",
		LogFieldMetal3Remediation, r.Metal3Remediation.Name,
		LogFieldTimeout, timeout.String())
	now := time.Now()

	// status is not updated yet
	if r.Metal3Remediation.Status.LastRemediated == nil {
		r.Log.V(VerbosityLevelDebug).Info("No last remediation time set")
		return false, timeout
	}

	if r.Metal3Remediation.Status.LastRemediated.Add(timeout).Before(now) {
		r.Log.V(VerbosityLevelDebug).Info("Time to remediate - timeout expired")
		return true, time.Duration(0)
	}

	lastRemediated := now.Sub(r.Metal3Remediation.Status.LastRemediated.Time)
	nextRemediation := timeout - lastRemediated + time.Second
	r.Log.V(VerbosityLevelDebug).Info("Not yet time to remediate",
		"nextRemediationIn", nextRemediation.String())
	return false, nextRemediation
}

// SetPowerOffAnnotation sets poweroff annotation on unhealthy host.
//
// The host is resolved through the possibly stale Metal3Machine, so the write
// is guarded twice against racing with MachineManager.Delete(), which releases
// the host and strips power off annotations in a single patch:
//   - the host must still be consumed by this Metal3Machine, and
//   - the patch carries the resourceVersion that was read, so a read taken
//     before the host was released fails with a conflict instead of
//     recreating an annotation that nothing would remove anymore.
func (r *RemediationManager) SetPowerOffAnnotation(ctx context.Context) error {
	r.Log.V(VerbosityLevelTrace).Info("Setting PowerOff annotation",
		LogFieldMetal3Remediation, r.Metal3Remediation.Name)
	host, _, err := r.GetUnhealthyHost(ctx)
	if err != nil {
		return err
	}
	if host == nil {
		return errors.New("unable to set a PowerOff Annotation, Host not found")
	}
	if !consumerRefMatches(host.Spec.ConsumerRef, r.Metal3Machine) {
		return fmt.Errorf("unable to set a PowerOff Annotation, Host %s/%s is not consumed by Metal3Machine %s",
			host.Namespace, host.Name, r.Metal3Machine.Name)
	}

	r.Log.Info("Adding PowerOff annotation to BareMetalHost",
		LogFieldHost, host.Name,
		LogFieldNamespace, host.Namespace)
	rebootMode := bmov1alpha1.RebootAnnotationArguments{}
	rebootMode.Mode = bmov1alpha1.RebootModeHard
	marshalledMode, err := json.Marshal(rebootMode)

	if err != nil {
		return err
	}

	original := host.DeepCopy()
	if host.Annotations == nil {
		host.Annotations = make(map[string]string)
	}
	host.Annotations[r.getPowerOffAnnotationKey()] = string(marshalledMode)
	return r.Client.Patch(ctx, host, client.MergeFromWithOptions(original, client.MergeFromWithOptimisticLock{}))
}

// RemovePowerOffAnnotation removes poweroff annotation from unhealthy host.
func (r *RemediationManager) RemovePowerOffAnnotation(ctx context.Context) error {
	r.Log.V(VerbosityLevelTrace).Info("Removing PowerOff annotation",
		LogFieldMetal3Remediation, r.Metal3Remediation.Name)
	host, helper, err := r.GetUnhealthyHost(ctx)
	if err != nil {
		return err
	}
	if host == nil {
		return errors.New("unable to remove PowerOff Annotation, Host not found")
	}

	r.Log.Info("Removing PowerOff annotation from BareMetalHost",
		LogFieldHost, host.Name,
		LogFieldNamespace, host.Namespace)
	delete(host.Annotations, r.getPowerOffAnnotationKey())
	return helper.Patch(ctx, host)
}

// IsPowerOffRequested returns true if poweroff annotation is set.
func (r *RemediationManager) IsPowerOffRequested(ctx context.Context) (bool, error) {
	r.Log.V(VerbosityLevelTrace).Info("Checking if PowerOff is requested")
	host, _, err := r.GetUnhealthyHost(ctx)
	if err != nil {
		return false, err
	}
	if host == nil {
		return false, errors.New("unable to check PowerOff Annotation, Host not found")
	}

	if _, ok := host.Annotations[r.getPowerOffAnnotationKey()]; ok {
		r.Log.V(VerbosityLevelDebug).Info("PowerOff annotation is set", LogFieldHost, host.Name)
		return true, nil
	}
	r.Log.V(VerbosityLevelDebug).Info("PowerOff annotation is not set", LogFieldHost, host.Name)
	return false, nil
}

// IsPoweredOn returns true if the host is powered on.
func (r *RemediationManager) IsPoweredOn(ctx context.Context) (bool, error) {
	r.Log.V(VerbosityLevelTrace).Info("Checking if host is powered on")
	host, _, err := r.GetUnhealthyHost(ctx)
	if err != nil {
		return false, err
	}
	if host == nil {
		return false, errors.New("unable to check power status, Host not found")
	}

	r.Log.V(VerbosityLevelDebug).Info("Host power status",
		LogFieldHost, host.Name,
		LogFieldPoweredOn, host.Status.PoweredOn)
	return host.Status.PoweredOn, nil
}

// SetUnhealthyAnnotation sets capm3.UnhealthyAnnotation on unhealthy host.
func (r *RemediationManager) SetUnhealthyAnnotation(ctx context.Context) error {
	r.Log.V(VerbosityLevelTrace).Info("Setting Unhealthy annotation")
	host, helper, err := r.GetUnhealthyHost(ctx)
	if err != nil {
		return err
	}
	if host == nil {
		return errors.New("unable to set an Unhealthy Annotation, Host not found")
	}

	r.Log.Info("Adding Unhealthy annotation to BareMetalHost",
		LogFieldHost, host.Name,
		LogFieldNamespace, host.Namespace)
	if host.Annotations == nil {
		host.Annotations = make(map[string]string, 1)
	}
	host.Annotations[infrav1.UnhealthyAnnotation] = "capm3/UnhealthyNode"
	return helper.Patch(ctx, host)
}

// GetUnhealthyHost gets the associated host for unhealthy machine. Returns nil if not found. Assumes the
// host is in the same namespace as the unhealthy machine.
func (r *RemediationManager) GetUnhealthyHost(ctx context.Context) (*bmov1alpha1.BareMetalHost, *patch.Helper, error) {
	r.Log.V(VerbosityLevelTrace).Info("Getting unhealthy BareMetalHost")
	host, err := getUnhealthyHost(ctx, r.Metal3Machine, r.Client, r.Log)
	if err != nil || host == nil {
		return host, nil, err
	}
	r.Log.V(VerbosityLevelDebug).Info("Found unhealthy BareMetalHost",
		LogFieldHost, host.Name,
		LogFieldState, host.Status.Provisioning.State)
	helper, err := patch.NewHelper(host, r.Client)
	return host, helper, err
}

func getUnhealthyHost(ctx context.Context, m3Machine *infrav1.Metal3Machine, cl client.Client,
	rLog logr.Logger,
) (*bmov1alpha1.BareMetalHost, error) {
	annotations := m3Machine.ObjectMeta.GetAnnotations()
	if annotations == nil {
		err := fmt.Errorf("unable to get %s annotations", m3Machine.Name)
		return nil, err
	}
	hostAnnotationValue, ok := annotations[HostAnnotation]
	if !ok {
		err := fmt.Errorf("unable to get %s HostAnnotation", m3Machine.Name)
		return nil, err
	}
	// The namespace prefix is ignored; the Metal3Machine's own namespace is always used
	// to prevent cross-namespace BareMetalHost references regardless of annotation content.
	_, hostName, err := cache.SplitMetaNamespaceKey(hostAnnotationValue)
	if err != nil {
		rLog.Error(err, "Error parsing annotation value",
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
		rLog.Info("Annotated BareMetalHost not found",
			LogFieldHost, hostName,
			LogFieldNamespace, m3Machine.Namespace)
		return nil, err
	} else if err != nil {
		return nil, err
	}
	// The machine's host annotation may be stale; only remediate a host
	// this Metal3Machine owns.
	if host.Spec.ConsumerRef == nil || !consumerRefMatches(host.Spec.ConsumerRef, m3Machine) {
		rLog.Info("Annotated BareMetalHost is not consumed by the Metal3Machine, refusing to remediate",
			LogFieldHost, hostName,
			LogFieldNamespace, m3Machine.Namespace)
		return nil, fmt.Errorf("BareMetalHost %s/%s is not consumed by Metal3Machine %s",
			m3Machine.Namespace, hostName, m3Machine.Name)
	}
	return &host, nil
}

// OnlineStatus returns hosts Online field value.
func (r *RemediationManager) OnlineStatus(host *bmov1alpha1.BareMetalHost) bool {
	return host.Spec.Online
}

// GetRemediationType return type of remediation strategy.
func (r *RemediationManager) GetRemediationType() infrav1.RemediationType {
	if r.Metal3Remediation.Spec.Strategy == nil {
		return ""
	}
	return r.Metal3Remediation.Spec.Strategy.Type
}

// RetryLimitIsSet returns true if retryLimit is set, false if not.
func (r *RemediationManager) RetryLimitIsSet() bool {
	if r.Metal3Remediation.Spec.Strategy == nil {
		return false
	}
	return r.Metal3Remediation.Spec.Strategy.RetryLimit > 0
}

// HasReachRetryLimit returns true if retryLimit is reached.
func (r *RemediationManager) HasReachRetryLimit() bool {
	if r.Metal3Remediation.Spec.Strategy == nil {
		return false
	}
	return r.Metal3Remediation.Spec.Strategy.RetryLimit == r.Metal3Remediation.Status.RetryCount
}

// SetRemediationPhase setting the state of the remediation.
func (r *RemediationManager) SetRemediationPhase(phase string) {
	r.Log.Info("Switching remediation phase",
		LogFieldRemediation, r.Metal3Remediation.Name,
		LogFieldNamespace, r.Metal3Remediation.Namespace,
		LogFieldPhase, phase)
	r.Metal3Remediation.Status.Phase = phase
}

// GetRemediationPhase returns current status of the remediation.
func (r *RemediationManager) GetRemediationPhase() string {
	return r.Metal3Remediation.Status.Phase
}

// GetLastRemediatedTime returns last remediation time.
func (r *RemediationManager) GetLastRemediatedTime() *metav1.Time {
	return r.Metal3Remediation.Status.LastRemediated
}

// SetLastRemediationTime setting last remediation timestamp on Status.
func (r *RemediationManager) SetLastRemediationTime(remediationTime *metav1.Time) {
	r.Log.V(VerbosityLevelDebug).Info("Setting last remediation time",
		LogFieldRemediation, r.Metal3Remediation.Name,
		LogFieldNamespace, r.Metal3Remediation.Namespace,
		"remediationTime", remediationTime)
	r.Metal3Remediation.Status.LastRemediated = remediationTime
}

// GetTimeoutSeconds returns timeout duration from remediation request Spec.
// Returns the configured TimeoutSeconds if set, otherwise returns the default timeout.
// A zero value indicates the field is not set and we should use the default instead.
// Validation ensures any non-zero value meets the minimum threshold (100 seconds).
func (r *RemediationManager) GetTimeoutSeconds() int32 {
	if r.Metal3Remediation.Spec.Strategy != nil && r.Metal3Remediation.Spec.Strategy.TimeoutSeconds != 0 {
		return r.Metal3Remediation.Spec.Strategy.TimeoutSeconds
	}
	return defaultTimeout
}

// IncreaseRetryCount increases the retry count on Status.
func (r *RemediationManager) IncreaseRetryCount() {
	r.Metal3Remediation.Status.RetryCount++
}

// SetOwnerRemediatedConditionNew sets MachineOwnerRemediatedCondition on CAPI machine object
// that have failed a healthcheck.
func (r *RemediationManager) SetOwnerRemediatedConditionNew(ctx context.Context) error {
	capiMachine, err := r.GetCapiMachine(ctx)
	if err != nil {
		r.Log.Info("Unable to fetch CAPI Machine",
			LogFieldRemediation, r.Metal3Remediation.Name,
			LogFieldNamespace, r.Metal3Remediation.Namespace,
			LogFieldError, err.Error())
		return err
	}

	// Like the MHC, never touch a Machine that is already being deleted.
	if !capiMachine.DeletionTimestamp.IsZero() {
		return nil
	}

	machineHelper, err := patch.NewHelper(capiMachine, r.Client)
	if err != nil {
		r.Log.Info("Unable to create patch helper for Machine",
			LogFieldMachine, capiMachine.Name,
			LogFieldNamespace, capiMachine.Namespace,
			LogFieldError, err.Error())
		return err
	}

	// MachineSet sets the v1beta1 condition to True when it deletes the Machine, so only add it if missing.
	if !deprecatedv1beta1conditions.Has(capiMachine, clusterv1.MachineOwnerRemediatedV1Beta1Condition) {
		deprecatedv1beta1conditions.MarkFalse(capiMachine,
			clusterv1.MachineOwnerRemediatedV1Beta1Condition,
			clusterv1.WaitingForRemediationV1Beta1Reason,
			clusterv1.ConditionSeverityWarning,
			"")
	}
	// Like the MHC, keep a reason the owner has already set, e.g. MachineDeleting.
	if c := conditions.Get(capiMachine, clusterv1.MachineOwnerRemediatedCondition); c == nil || c.Status == metav1.ConditionTrue {
		conditions.Set(capiMachine, metav1.Condition{
			Type:    clusterv1.MachineOwnerRemediatedCondition,
			Status:  metav1.ConditionFalse,
			Reason:  clusterv1.MachineOwnerRemediatedWaitingForRemediationReason,
			Message: "Waiting for remediation",
		})
	}
	err = machineHelper.Patch(ctx, capiMachine)
	if err != nil {
		r.Log.Info("Unable to patch Machine",
			LogFieldMachine, capiMachine.Name,
			LogFieldNamespace, capiMachine.Namespace,
			LogFieldError, err.Error())
		return err
	}
	return nil
}

// GetCapiMachine returns CAPI machine object owning the current resource.
func (r *RemediationManager) GetCapiMachine(ctx context.Context) (*clusterv1.Machine, error) {
	capiMachine, err := util.GetOwnerMachine(ctx, r.Client, r.Metal3Remediation.ObjectMeta)
	if err != nil {
		return nil, fmt.Errorf("metal3Remediation's owner Machine could not be retrieved: %w", err)
	}
	return capiMachine, nil
}

// GetNode returns the Node associated with the machine in the current context.
func (r *RemediationManager) GetNode(ctx context.Context, clusterClient v1.CoreV1Interface) (*corev1.Node, error) {
	capiMachine, err := r.GetCapiMachine(ctx)
	if err != nil {
		return nil, fmt.Errorf("metal3Remediation's node could not be retrieved: %w", err)
	}
	if !capiMachine.Status.NodeRef.IsDefined() {
		return nil, errors.New("metal3Remediation's node could not be retrieved, machine's nodeRef is nil")
	}

	node, err := clusterClient.Nodes().Get(ctx, capiMachine.Status.NodeRef.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil //nolint:nilnil
	} else if err != nil {
		return nil, fmt.Errorf("could not get cluster node: %w", err)
	}
	return node, nil
}

// UpdateNode updates the given node.
func (r *RemediationManager) UpdateNode(ctx context.Context, clusterClient v1.CoreV1Interface, node *corev1.Node) error {
	_, err := clusterClient.Nodes().Update(ctx, node, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("could not update cluster node %s: %w", node.Name, err)
	}
	return nil
}

// DeleteNode deletes the given node.
func (r *RemediationManager) DeleteNode(ctx context.Context, clusterClient v1.CoreV1Interface, node *corev1.Node) error {
	if !node.DeletionTimestamp.IsZero() {
		return nil
	}

	err := clusterClient.Nodes().Delete(ctx, node.Name, metav1.DeleteOptions{})
	if err != nil {
		return fmt.Errorf("could not delete cluster node %s: %w", node.Name, err)
	}
	return nil
}

// getClusterConfig returns the workload Cluster object.
func (r *RemediationManager) getClusterConfig(ctx context.Context) (*clusterv1.Cluster, error) {
	capiMachine, err := r.GetCapiMachine(ctx)
	if err != nil {
		return nil, fmt.Errorf("metal3Remediation's node could not be retrieved: %w", err)
	}

	cluster, err := util.GetClusterFromMetadata(ctx, r.Client, capiMachine.ObjectMeta)
	if err != nil {
		return nil, fmt.Errorf("machine is missing cluster label or cluster does not exist: %w", err)
	}

	return cluster, nil
}

// GetClusterClient returns the client for interacting with the target cluster.
func (r *RemediationManager) GetClusterClient(ctx context.Context) (v1.CoreV1Interface, error) {
	if r.CapiClientGetter == nil {
		return nil, errors.New("cluster client getter is not configured")
	}

	cluster, err := r.getClusterConfig(ctx)
	if err != nil {
		return nil, err
	}

	clusterClient, err := r.CapiClientGetter(ctx, r.Client, cluster)
	if err != nil {
		return nil, fmt.Errorf("could not get cluster client: %w", err)
	}

	return clusterClient, nil
}

// getClusterStorageClient returns a storage client for the workload cluster.
func (r *RemediationManager) getClusterStorageClient(ctx context.Context) (storagev1client.StorageV1Interface, error) {
	if r.StorageClientGetter == nil {
		return nil, errors.New("storage client getter is not configured")
	}

	cluster, err := r.getClusterConfig(ctx)
	if err != nil {
		return nil, err
	}

	storageClient, err := r.StorageClientGetter(ctx, r.Client, cluster)
	if err != nil {
		return nil, fmt.Errorf("could not get cluster storage client: %w", err)
	}

	return storageClient, nil
}

// SetNodeBackupAnnotations sets the given node annotations and labels as remediation annotations.
// Returns whether annotations were set or modified, or not.
func (r *RemediationManager) SetNodeBackupAnnotations(annotations string, labels string) bool {
	rem := r.Metal3Remediation
	if rem.Annotations == nil {
		rem.Annotations = make(map[string]string)
	}
	if rem.Annotations[nodeAnnotationsBackupAnnotation] != annotations ||
		rem.Annotations[nodeLabelsBackupAnnotation] != labels {
		rem.Annotations[nodeAnnotationsBackupAnnotation] = annotations
		rem.Annotations[nodeLabelsBackupAnnotation] = labels
		return true
	}
	return false
}

// GetNodeBackupAnnotations gets the stringified annotations and labels from the remediation annotations.
func (r *RemediationManager) GetNodeBackupAnnotations() (annotations, labels string) {
	rem := r.Metal3Remediation
	if rem.Annotations == nil {
		return "", ""
	}
	annotations = rem.Annotations[nodeAnnotationsBackupAnnotation]
	labels = rem.Annotations[nodeLabelsBackupAnnotation]
	return
}

// RemoveNodeBackupAnnotations removes the node backup annotation from the remediation resource.
func (r *RemediationManager) RemoveNodeBackupAnnotations() {
	rem := r.Metal3Remediation
	if rem.Annotations == nil {
		return
	}
	delete(rem.Annotations, nodeAnnotationsBackupAnnotation)
	delete(rem.Annotations, nodeLabelsBackupAnnotation)
}

// getPowerOffAnnotationKey returns the key of the power off annotation.
func (r *RemediationManager) getPowerOffAnnotationKey() string {
	return fmt.Sprintf(powerOffAnnotation, r.Metal3Remediation.UID)
}

func (r *RemediationManager) HasOutOfServiceTaint(node *corev1.Node) bool {
	for _, taint := range node.Spec.Taints {
		if taint.MatchTaint(outOfServiceTaint) {
			return true
		}
	}
	return false
}

func (r *RemediationManager) AddOutOfServiceTaint(ctx context.Context, clusterClient v1.CoreV1Interface, node *corev1.Node) error {
	taint := outOfServiceTaint
	now := metav1.Now()
	taint.TimeAdded = &now
	node.Spec.Taints = append(node.Spec.Taints, *taint)
	if err := r.UpdateNode(ctx, clusterClient, node); err != nil {
		return fmt.Errorf("failed to add out-of-service taint on node %s: %w", node.Name, err)
	}
	r.Log.Info("Added out-of-service taint", LogFieldNode, node.Name)
	return nil
}

func (r *RemediationManager) RemoveOutOfServiceTaint(ctx context.Context, clusterClient v1.CoreV1Interface, node *corev1.Node) error {
	newTaints := []corev1.Taint{}

	var hasTaint bool
	for _, taint := range node.Spec.Taints {
		if taint.MatchTaint(outOfServiceTaint) {
			hasTaint = true
			continue
		}
		newTaints = append(newTaints, taint)
	}

	if !hasTaint {
		return nil
	}

	node.Spec.Taints = newTaints
	if err := r.UpdateNode(ctx, clusterClient, node); err != nil {
		return fmt.Errorf("failed to remove out-of-service taint on node %s: %w", node.Name, err)
	}

	r.Log.Info("Removed out-of-service taint", LogFieldNode, node.Name)
	return nil
}

func (r *RemediationManager) IsNodeDrained(ctx context.Context, clusterClient v1.CoreV1Interface, node *corev1.Node) bool {
	// Apply server-side filtering to avoid listing all pods in the cluster.
	// This assumes that the node name is unique across the cluster.
	pods, err := clusterClient.Pods("").List(ctx, metav1.ListOptions{
		FieldSelector: "spec.nodeName=" + node.Name,
	})
	if err != nil {
		r.Log.Error(err, "Failed to list pods in cluster")
		return false
	}

	for _, pod := range pods.Items {
		if pod.ObjectMeta.DeletionTimestamp != nil {
			r.Log.Info("Waiting for terminating pod",
				LogFieldNode, node.Name,
				LogFieldPod, pod.Name)
			return false
		}
	}

	storageClient, err := r.getClusterStorageClient(ctx)
	if err != nil {
		r.Log.Error(err, "Failed to get workload cluster storage client")
		return false
	}

	// Listing volume attachment does not support field selector, so we need to list all and
	// filter by node name.
	volumeAttachments, err := storageClient.VolumeAttachments().List(ctx, metav1.ListOptions{})
	if err != nil {
		r.Log.Error(err, "Failed to list volumeAttachments in workload cluster")
		return false
	}

	for _, va := range volumeAttachments.Items {
		if va.Spec.NodeName == node.Name {
			r.Log.Info("Waiting for volumeAttachment deletion",
				LogFieldNode, va.Spec.NodeName,
				LogFieldVolumeAttachment, va.Name,
				"attached", va.Status.Attached)
			return false
		}
	}

	return true
}
