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

package v1beta2

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	capierrors "sigs.k8s.io/cluster-api/api/deprecated/errors"
)

const (
	// MachineFinalizer allows ReconcileMetal3Machine to clean up resources associated with Metal3Machine before
	// removing it from the apiserver.
	MachineFinalizer     = "metal3machine.infrastructure.cluster.x-k8s.io"
	CleaningModeDisabled = "disabled"
	CleaningModeMetadata = "metadata"
	ClonedFromGroupKind  = "Metal3MachineTemplate.infrastructure.cluster.x-k8s.io"
	LiveIsoDiskFormat    = "live-iso"
)

// Metal3Machine's Ready condition and corresponding reasons that will be used in v1Beta2 API version.
const (
	// Metal3MachineReadyCondition is true if the Metal3Machine's deletionTimestamp is not set, Metal3Machine's
	// BareMetalHostProvisioned is true.
	Metal3MachineReadyCondition = clusterv1.ReadyCondition

	// Metal3MachineReadyReason surfaces when the Metal3Machine readiness criteria is met.
	Metal3MachineReadyReason = clusterv1.ReadyReason

	// Metal3MachineNotReadyReason surfaces when the Metal3Machine readiness criteria is not met.
	Metal3MachineNotReadyReason = clusterv1.NotReadyReason

	// Metal3MachineReadyUnknownReason surfaces when at least one Metal3Machine readiness criteria is unknown
	// and no Metal3Machine readiness criteria is not met.
	Metal3MachineReadyUnknownReason = clusterv1.ReadyUnknownReason
)

// Metal3Machine condition and corresponding reasons that will be used in v1Beta2 API version.
const (
	// AssociateBareMetalHostCondition documents the status of the association of Metal3Machine with a BareMetalHost.
	AssociateBareMetalHostCondition = "AssociateBareMetalHost"

	// AssociateBareMetalHostFailedReason documents any errors while associating Metal3Machine with a BareMetalHost.
	AssociateBareMetalHostFailedReason = "AssociateBareMetalHostFailed"

	// AssociateBareMetalHostSuccessReason surfaces when the Metal3Machine is successfully associated with a BareMetalHost.
	AssociateBareMetalHostSuccessReason = "AssociateBareMetalHostSuccess"

	// AssociateBareMetalHostViaNodeReuseSuccessReason surfaces when the Metal3Machine is successfully associated with a BareMetalHost via node reuse.
	AssociateBareMetalHostViaNodeReuseSuccessReason = "AssociateBareMetalHostViaNodeReuseSuccess"

	// WaitingForBareMetalHostInFailureDomainReason surfaces that the Metal3Machine has a failure domain
	// assigned, failure domain fallback is disabled and no available BareMetalHost carries a matching
	// failure-domain label. The Metal3Machine keeps requeueing until such a host becomes available.
	WaitingForBareMetalHostInFailureDomainReason = "WaitingForBareMetalHostInFailureDomain"

	// WaitingForClusterInfrastructureReadyReason used when waiting for cluster
	// infrastructure to be ready before proceeding.
	WaitingForClusterInfrastructureReadyReason = clusterv1.WaitingForClusterInfrastructureReadyReason

	// WaitingForBootstrapDataReason used when waiting for bootstrap to be ready before proceeding.
	WaitingForBootstrapDataReason = clusterv1.WaitingForBootstrapDataReason

	// WaitingForMetal3MachineOwnerRefReason is used when Metal3Machine is waiting for OwnerReference to be
	// set before proceeding.
	WaitingForMetal3MachineOwnerRefReason = "WaitingForMetal3MachineOwnerRef"

	// WaitingforMetal3ClusterReason is used when Metal3Machine is waiting for Metal3Cluster.
	WaitingforMetal3ClusterReason = "WaitingforMetal3Cluster"

	// BareMetalHostPauseAnnotationRemoveFailedReason is used when failed to remove/check pause annotation on associated BareMetalHost.
	BareMetalHostPauseAnnotationRemoveFailedReason = "BareMetalHostPauseAnnotationRemoveFailed"

	// BareMetalHostPauseAnnotationSetFailedReason is used when failed to set pause annotation on associated BareMetalHost.
	BareMetalHostPauseAnnotationSetFailedReason = "BareMetalHostPauseAnnotationSetFailed"

	// AssociateMetal3MachineMetaDataCondition documents the transition of a Metal3Machine into a Kubernetes Node.
	AssociateMetal3MachineMetaDataCondition = "AssociateMetal3MachineMetaData"

	// AssociateMetal3MachineMetaDataFailedReason is used when failed to associate Metadata to Metal3Machine.
	AssociateMetal3MachineMetaDataFailedReason = "AssociateMetal3MachineMetaDataFailed"

	// AssociateMetal3MachineMetaDataSuccessReason is used when successfully associated Metadata to Metal3Machine.
	AssociateMetal3MachineMetaDataSuccessReason = "AssociateMetal3MachineMetaDataSuccess"

	// Metal3DataReadyCondition reports a summary of Metal3Data status.
	Metal3DataReadyCondition = "Metal3DataReady"

	// WaitingForMetal3DataReason used when waiting for Metal3Data
	// to be ready before proceeding.
	WaitingForMetal3DataReason = "WaitingForMetal3Data"

	// Metal3DataSecretsReadyReason used when metal3data secrets are ready
	// to be ready before proceeding.
	Metal3DataSecretsReadyReason = "Metal3DataSecretsReady"

	// SecretsSetExternallyReason used when metal3data secrets are ready
	// to be ready before proceeding.
	SecretsSetExternallyReason = "SecretsSetExternally"

	// DisassociateM3MetaDataFailedReason is used when failed to remove OwnerReference of Meta3DataTemplate.
	DisassociateM3MetaDataFailedReason = "DisassociateM3MetaDataFailed"

	// DeletingReason (Severity=Info) documents a condition not in Status=True because the underlying object it is currently being deleted.
	Metal3MachineDeletingReason = clusterv1.DeletingReason

	// Metal3MachineDeletingFailedReason (Severity=Warning) documents a condition not in Status=True because the underlying object
	// encountered problems during deletion. This is a warning because the reconciler will retry deletion.
	Metal3MachineDeletingFailedReason = "DeletionFailed"

	// CreateMachineErrorReason surfaces when an error occurs during machine creation.
	CreateMachineErrorReason = string(CreateMachineError)

	// UpdateMachineErrorReason surfaces when an error occurs during machine update.
	UpdateMachineErrorReason = string(UpdateMachineError)

	// DeleteMachineErrorReason surfaces when an error occurs during machine deletion.
	DeleteMachineErrorReason = string(DeleteMachineError)

	// InvalidConfigurationMachineReason is used to indicate that the Metal3Machine
	// has an invalid configuration.
	InvalidConfigurationMachineReason = string(InvalidConfigurationMachineError)
)

// Metal3MachineSpec defines the desired state of Metal3Machine.
// Either image or customDeploy is required, so this object is never empty.
type Metal3MachineSpec struct {
	// providerID must match the provider ID as seen on the node object corresponding to this machine.
	// For Kubernetes Nodes running on the Metal3 provider, this value is set by the corresponding CPI component
	// and it has the format metal3://<namespace>/<bmh-name>/<m3m-name>.
	// The legacy format (metal3://<bmh-uuid>) will be deprecated in CAPM3 v1.13
	// and removed in CAPM3 v1.14.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=512
	ProviderID string `json:"providerID,omitempty"`

	// image is the image to be provisioned.
	// Either image or customDeploy is required.
	// +optional
	Image Image `json:"image,omitempty,omitzero"`

	// customDeploy is a custom deploy procedure.
	// Either image or customDeploy is required.
	// +optional
	CustomDeploy CustomDeploy `json:"customDeploy,omitempty,omitzero"`

	// userData references the Secret that holds user data needed by the bare metal
	// operator. The Namespace is optional; it will default to the metal3machine's
	// namespace if not specified.
	// +optional
	UserData *corev1.SecretReference `json:"userData,omitempty"`

	// hostSelector specifies matching criteria for labels on BareMetalHosts.
	// This is used to limit the set of BareMetalHost objects considered for
	// claiming for a metal3machine.
	// +optional
	HostSelector *HostSelector `json:"hostSelector,omitempty"`

	// dataTemplate is a reference to a Metal3DataTemplate object containing
	// a template of metadata to be rendered. Metadata keys defined in the
	// metadataTemplate take precedence over keys defined in metadata field.
	// +optional
	DataTemplate *Metal3ObjectRef `json:"dataTemplate,omitempty"`

	// metaData is an object storing the reference to the secret containing the
	// metadata given by the user.
	// +optional
	MetaData *corev1.SecretReference `json:"metaData,omitempty"`

	// networkData is an object storing the reference to the secret containing the
	// network data given by the user.
	// +optional
	NetworkData *corev1.SecretReference `json:"networkData,omitempty"`

	// automatedCleaningMode determines the mode of automated cleaning.
	// When set to disabled, automated cleaning of host disks will be skipped
	// during provisioning and deprovisioning.
	// +kubebuilder:validation:Enum:=metadata;disabled
	// +optional
	AutomatedCleaningMode string `json:"automatedCleaningMode,omitempty,omitzero"`

	// failureDomain is the failure domain unique identifier this machine should be attached to, as defined in Cluster API.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	FailureDomain string `json:"failureDomain,omitempty"`
}

// Metal3MachineStatus defines the observed state of Metal3Machine.
type Metal3MachineStatus struct {
	// conditions represents the observations of a Metal3Machine's current state.
	// Known condition types are Ready, AssociateBareMetalHost, AssociateMetal3MachineMetaData, Metal3DataReady and Paused.
	// +optional
	// +listType=map
	// +listMapKey=type
	// +kubebuilder:validation:MaxItems=32
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// lastUpdated identifies when this status was last observed.
	// +optional
	LastUpdated *metav1.Time `json:"lastUpdated,omitempty"`

	// addresses contains the associated addresses for the machine.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=256
	Addresses []clusterv1.MachineAddress `json:"addresses,omitempty"`

	// failureDomain is the failure domain of the BareMetalHost this
	// Metal3Machine is associated with, taken from the host's
	// infrastructure.cluster.x-k8s.io/failure-domain label and refreshed
	// whenever the Metal3Machine is updated from its host. It is empty while
	// no host is associated or when the host carries no such label, and it
	// can differ from spec.failureDomain when the machine fell back to a host
	// outside its assigned failure domain.
	// NOTE: this field is part of the Cluster API contract and is surfaced on Machine.status.failureDomain.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	FailureDomain string `json:"failureDomain,omitempty"`

	// initialization provides observations of the Metal3Machine initialization process.
	// NOTE: Fields in this struct are part of the Cluster API contract and are used to orchestrate initial Machine provisioning.
	// +optional
	Initialization Metal3MachineInitializationStatus `json:"initialization,omitempty,omitzero"`

	// userData references the Secret that holds user data needed by the bare metal
	// operator. The Namespace is optional; it will default to the metal3machine's
	// namespace if not specified.
	// +optional
	UserData *corev1.SecretReference `json:"userData,omitempty"`

	// renderedData is a reference to a rendered Metal3Data object containing
	// the references to metaData and networkData secrets.
	// +optional
	RenderedData *Metal3ObjectRef `json:"renderedData,omitempty"`

	// metaData is an object storing the reference to the secret containing the
	// metadata used to deploy the BareMetalHost.
	// +optional
	MetaData *corev1.SecretReference `json:"metaData,omitempty"`

	// networkData is an object storing the reference to the secret containing the
	// network data used to deploy the BareMetalHost.
	// +optional
	NetworkData *corev1.SecretReference `json:"networkData,omitempty"`

	// deprecated groups all the status fields that are deprecated and will be removed when all the nested field are removed.
	// +optional
	Deprecated *Metal3MachineDeprecatedStatus `json:"deprecated,omitempty"`
}

// Metal3MachineInitializationStatus provides observations of the Metal3Machine initialization process.
// +kubebuilder:validation:MinProperties=1
type Metal3MachineInitializationStatus struct {
	// provisioned is true when the infrastructure provider reports that the Machine's infrastructure is fully provisioned.
	// NOTE: this field is part of the Cluster API contract, and it is used to orchestrate initial Machine provisioning.
	// +optional
	Provisioned *bool `json:"provisioned,omitempty"`
}

// Metal3MachineDeprecatedStatus groups all the status fields that are deprecated and will be removed in a future version.
// See https://github.com/kubernetes-sigs/cluster-api/blob/main/docs/proposals/20240916-improve-status-in-CAPI-resources.md for more context.
type Metal3MachineDeprecatedStatus struct {
	// v1beta1 groups all the status fields that are deprecated and will be removed when support for v1beta1 will be dropped.
	//
	// Deprecated: This field is deprecated and is going to be removed when support for v1beta1 will be dropped. Please see https://github.com/kubernetes-sigs/cluster-api/blob/main/docs/proposals/20240916-improve-status-in-CAPI-resources.md for more details.
	//
	// +optional
	V1Beta1 *Metal3MachineV1Beta1DeprecatedStatus `json:"v1beta1,omitempty"`
}

// Metal3MachineV1Beta1DeprecatedStatus groups all the status fields that are deprecated and will be removed when support for v1beta1 will be dropped.
// See https://github.com/kubernetes-sigs/cluster-api/blob/main/docs/proposals/20240916-improve-status-in-CAPI-resources.md for more context.
type Metal3MachineV1Beta1DeprecatedStatus struct {
	// conditions defines current service state of the Metal3Machine.
	//
	// Deprecated: This field is deprecated and is going to be removed when support for v1beta1 will be dropped. Please see https://github.com/kubernetes-sigs/cluster-api/blob/main/docs/proposals/20240916-improve-status-in-CAPI-resources.md for more details.
	//
	// +optional
	Conditions clusterv1.Conditions `json:"conditions,omitempty"`

	// failureReason will be set in the event that there is a terminal problem
	// reconciling the metal3machine and will contain a succinct value suitable
	// for machine interpretation.
	//
	// This field should not be set for transitive errors that a controller
	// faces that are expected to be fixed automatically over
	// time (like service outages), but instead indicate that something is
	// fundamentally wrong with the metal3machine's spec or the configuration of
	// the controller, and that manual intervention is required. Examples
	// of terminal errors would be invalid combinations of settings in the
	// spec, values that are unsupported by the controller, or the
	// responsible controller itself being critically misconfigured.
	//
	// Any transient errors that occur during the reconciliation of
	// metal3machines can be added as events to the metal3machine object
	// and/or logged in the controller's output.
	//
	// Deprecated: This field is deprecated and is going to be removed when support for v1beta1 will be dropped. Please see https://github.com/kubernetes-sigs/cluster-api/blob/main/docs/proposals/20240916-improve-status-in-CAPI-resources.md for more details.
	//
	// +optional
	FailureReason *capierrors.MachineStatusError `json:"failureReason,omitempty"`

	// failureMessage will be set in the event that there is a terminal problem
	// reconciling the metal3machine and will contain a more verbose string suitable
	// for logging and human consumption.
	//
	// This field should not be set for transitive errors that a controller
	// faces that are expected to be fixed automatically over
	// time (like service outages), but instead indicate that something is
	// fundamentally wrong with the metal3machine's spec or the configuration of
	// the controller, and that manual intervention is required. Examples
	// of terminal errors would be invalid combinations of settings in the
	// spec, values that are unsupported by the controller, or the
	// responsible controller itself being critically misconfigured.
	//
	// Any transient errors that occur during the reconciliation of
	// metal3machines can be added as events to the metal3machine object
	// and/or logged in the controller's output.
	//
	// Deprecated: This field is deprecated and is going to be removed when support for v1beta1 will be dropped. Please see https://github.com/kubernetes-sigs/cluster-api/blob/main/docs/proposals/20240916-improve-status-in-CAPI-resources.md for more details.
	//
	// +optional
	FailureMessage *string `json:"failureMessage,omitempty"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
// +kubebuilder:resource:path=metal3machines,scope=Namespaced,categories=cluster-api,shortName=m3m;m3machine;m3machines;metal3m;metal3machine
// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp",description="Time duration since creation of Metal3Machine"
// +kubebuilder:printcolumn:name="ProviderID",type="string",JSONPath=".spec.providerID",description="Provider ID"
// +kubebuilder:printcolumn:name="Provisioned",type="string",JSONPath=".status.initialization.provisioned",description="Metal3Machine is provisioned"
// +kubebuilder:printcolumn:name="Cluster",type="string",JSONPath=".metadata.labels.cluster\\.x-k8s\\.io/cluster-name",description="Cluster to which this M3Machine belongs"

// Metal3Machine is the Schema for the metal3machines API.
type Metal3Machine struct {
	metav1.TypeMeta `json:",inline"`
	// metadata is the standard object's metadata.
	// +optional
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// spec defines the desired state of Metal3Machine.
	// +optional
	Spec Metal3MachineSpec `json:"spec,omitempty"`

	// status defines the observed state of Metal3Machine.
	// +optional
	Status Metal3MachineStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// Metal3MachineList contains a list of Metal3Machine.
type Metal3MachineList struct {
	metav1.TypeMeta `json:",inline"`
	// metadata is the standard list's metadata.
	// More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#lists-and-simple-kinds
	// +optional
	metav1.ListMeta `json:"metadata,omitempty"`

	// items is the list of Metal3Machines.
	Items []Metal3Machine `json:"items"`
}

// GetConditions returns the list of conditions for an Metal3Machine API object.
func (c *Metal3Machine) GetConditions() []metav1.Condition {
	return c.Status.Conditions
}

// SetConditions will set the given conditions on an Metal3Machine object.
func (c *Metal3Machine) SetConditions(conditions []metav1.Condition) {
	c.Status.Conditions = conditions
}

func init() {
	objectTypes = append(objectTypes, &Metal3Machine{}, &Metal3MachineList{})
}

// GetV1Beta1Conditions returns the set of conditions for this object.
func (c *Metal3Machine) GetV1Beta1Conditions() clusterv1.Conditions {
	if c.Status.Deprecated == nil || c.Status.Deprecated.V1Beta1 == nil {
		return nil
	}
	return c.Status.Deprecated.V1Beta1.Conditions
}

// SetV1Beta1Conditions sets the conditions on this object.
func (c *Metal3Machine) SetV1Beta1Conditions(conditions clusterv1.Conditions) {
	if c.Status.Deprecated == nil {
		c.Status.Deprecated = &Metal3MachineDeprecatedStatus{}
	}
	if c.Status.Deprecated.V1Beta1 == nil {
		c.Status.Deprecated.V1Beta1 = &Metal3MachineV1Beta1DeprecatedStatus{}
	}
	c.Status.Deprecated.V1Beta1.Conditions = conditions
}
