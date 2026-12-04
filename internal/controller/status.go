package controller

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	databasev1alpha1 "github.com/kash2104/villagedb-operator/api/v1alpha1"
)

var permanentReasons = map[string]bool{
	databasev1alpha1.ReasonMissingCredentials: true,
	databasev1alpha1.ReasonInvalidCredentials: true,
	databasev1alpha1.ReasonResourceConflict:   true,
	databasev1alpha1.ReasonStorageMismatch:    true,
}

type conditionState struct {
	status  metav1.ConditionStatus
	reason  string
	message string
}

func computeStatus(villageDB *databasev1alpha1.VillageDB, observed *observedResources, reconcileErr error) *databasev1alpha1.VillageDBStatus {
	status := villageDB.Status.DeepCopy()
	if reconcileErr != nil {
		return status
	}
	status.Endpoint = databaseEndpoint(villageDB)

	available := availability(observed)
	ready := available
	if len(observed.blockers) > 0 {
		blocker := observed.blockers[0]
		ready = conditionState{status: metav1.ConditionFalse, reason: blocker.reason, message: blocker.message}
	}

	switch {
	case ready.status == metav1.ConditionTrue:
		status.Phase = databasev1alpha1.PhaseRunning
		status.ObservedVersion = villageDB.Spec.Version
	case permanentReasons[ready.reason]:
		status.Phase = databasev1alpha1.PhaseFailed
	default:
		status.Phase = databasev1alpha1.PhasePending
	}

	setCondition(status, villageDB.Generation, databasev1alpha1.ConditionAvailable, available)
	setCondition(status, villageDB.Generation, databasev1alpha1.ConditionReady, ready)
	return status
}

func availability(observed *observedResources) conditionState {
	if observed.claim == nil || observed.claim.Status.Phase != corev1.ClaimBound {
		return conditionState{
			status:  metav1.ConditionFalse,
			reason:  databasev1alpha1.ReasonStorageProvisioning,
			message: "Waiting for the data PVC to be bound",
		}
	}
	if observed.statefulSet == nil || observed.statefulSet.Status.ReadyReplicas < 1 {
		return conditionState{
			status:  metav1.ConditionFalse,
			reason:  databasev1alpha1.ReasonDatabaseStarting,
			message: "Waiting for the database to accept authenticated connections",
		}
	}
	return conditionState{
		status:  metav1.ConditionTrue,
		reason:  databasev1alpha1.ReasonDatabaseReady,
		message: "Database is accepting authenticated connections",
	}
}

func setCondition(status *databasev1alpha1.VillageDBStatus, generation int64, conditionType string, state conditionState) {
	meta.SetStatusCondition(&status.Conditions, metav1.Condition{
		Type:               conditionType,
		Status:             state.status,
		Reason:             state.reason,
		Message:            state.message,
		ObservedGeneration: generation,
	})
}

func (r *VillageDBReconciler) updateStatus(ctx context.Context, villageDB *databasev1alpha1.VillageDB, desired *databasev1alpha1.VillageDBStatus) error {
	if equality.Semantic.DeepEqual(&villageDB.Status, desired) {
		return nil
	}
	villageDB.Status = *desired
	if err := r.Status().Update(ctx, villageDB); err != nil {
		return fmt.Errorf("updating VillageDB status: %w", err)
	}
	return nil
}
