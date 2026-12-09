package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

const ImageRepository = "villagesql/server"

type VillageDBPhase string

const (
	PhasePending VillageDBPhase = "Pending"
	PhaseRunning VillageDBPhase = "Running"
	PhaseFailed  VillageDBPhase = "Failed"
)

const (
	ConditionReady     = "Ready"
	ConditionAvailable = "Available"
)

const (
	ReasonProvisioning           = "Provisioning"
	ReasonStorageProvisioning    = "StorageProvisioning"
	ReasonPodScheduling          = "PodScheduling"
	ReasonDatabaseStarting       = "DatabaseStarting"
	ReasonDatabaseReady          = "DatabaseReady"
	ReasonDatabaseUnavailable    = "DatabaseUnavailable"
	ReasonDatabaseCrashLooping   = "DatabaseCrashLooping"
	ReasonImagePullFailed        = "ImagePullFailed"
	ReasonMissingCredentials     = "MissingCredentials"
	ReasonInvalidCredentials     = "InvalidCredentials"
	ReasonStorageMissing         = "StorageMissing"
	ReasonStorageMismatch        = "StorageMismatch"
	ReasonResourceConflict       = "ResourceConflict"
	ReasonResourceCreationFailed = "ResourceCreationFailed"
)

type StorageSpec struct {
	// +kubebuilder:validation:XValidation:rule="!isQuantity(string(self)) || quantity(string(self)).compareTo(quantity('1Gi')) >= 0",message="storage.size must be at least 1Gi"
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="storage.size is immutable; storage expansion is not supported"
	Size resource.Quantity `json:"size"`
}

type VillageDBSpec struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`
	// +kubebuilder:validation:XValidation:rule="self != 'latest'",message="version must be a pinned image tag, not latest"
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="version is immutable; database upgrades are not supported"
	Version string `json:"version"`

	Storage StorageSpec `json:"storage"`
}

type VillageDBStatus struct {
	ObservedVersion string `json:"observedVersion,omitempty"`

	// +kubebuilder:validation:Enum=Pending;Running;Failed
	Phase VillageDBPhase `json:"phase,omitempty"`

	Endpoint string `json:"endpoint,omitempty"`

	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=vdb
// +kubebuilder:printcolumn:name="Version",type=string,JSONPath=`.spec.version`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Endpoint",type=string,JSONPath=`.status.endpoint`,priority=1
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type VillageDB struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   VillageDBSpec   `json:"spec"`
	Status VillageDBStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type VillageDBList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []VillageDB `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &VillageDB{}, &VillageDBList{})
		return nil
	})
}
