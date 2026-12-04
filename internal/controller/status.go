package controller

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	databasev1alpha1 "github.com/kash2104/villagedb-operator/api/v1alpha1"
)

var permanentReasons = map[string]bool{
	databasev1alpha1.ReasonMissingCredentials:   true,
	databasev1alpha1.ReasonInvalidCredentials:   true,
	databasev1alpha1.ReasonResourceConflict:     true,
	databasev1alpha1.ReasonStorageMismatch:      true,
	databasev1alpha1.ReasonImagePullFailed:      true,
	databasev1alpha1.ReasonDatabaseCrashLooping: true,
}

var imagePullFailures = map[string]bool{
	"ErrImagePull":     true,
	"ImagePullBackOff": true,
	"InvalidImageName": true,
}

type conditionState struct {
	status    metav1.ConditionStatus
	reason    string
	message   string
	permanent bool
}

func (c conditionState) isTrue() bool {
	return c.status == metav1.ConditionTrue
}

func notReady(reason, message string) conditionState {
	return conditionState{
		status:    metav1.ConditionFalse,
		reason:    reason,
		message:   message,
		permanent: permanentReasons[reason],
	}
}

func computeStatus(villageDB *databasev1alpha1.VillageDB, observed *observedResources, reconcileErr error) *databasev1alpha1.VillageDBStatus {
	status := villageDB.Status.DeepCopy()
	status.Endpoint = databaseEndpoint(villageDB)

	if reconcileErr != nil {
		failure := reconcileFailure(reconcileErr)
		setCondition(status, villageDB.Generation, databasev1alpha1.ConditionReady, failure)
		status.Phase = phaseFor(failure)
		return status
	}

	available := availability(observed)
	ready := available
	if len(observed.blockers) > 0 {
		ready = notReady(observed.blockers[0].reason, observed.blockers[0].message)
	}

	if available.isTrue() {
		status.ObservedVersion = runningVersion(observed.pod)
	}
	status.Phase = phaseFor(ready)
	setCondition(status, villageDB.Generation, databasev1alpha1.ConditionAvailable, available)
	setCondition(status, villageDB.Generation, databasev1alpha1.ConditionReady, ready)
	return status
}

func phaseFor(ready conditionState) databasev1alpha1.VillageDBPhase {
	switch {
	case ready.isTrue():
		return databasev1alpha1.PhaseRunning
	case ready.permanent:
		return databasev1alpha1.PhaseFailed
	default:
		return databasev1alpha1.PhasePending
	}
}

func reconcileFailure(err error) conditionState {
	failure := notReady(databasev1alpha1.ReasonResourceCreationFailed, err.Error())
	failure.permanent = isPermanentAPIError(err)
	return failure
}

func isPermanentAPIError(err error) bool {
	return apierrors.IsInvalid(err) || apierrors.IsForbidden(err) || apierrors.IsBadRequest(err)
}

func availability(observed *observedResources) conditionState {
	if observed.statefulSet == nil || observed.claim == nil {
		return notReady(databasev1alpha1.ReasonProvisioning, "Creating database resources")
	}
	pod := observed.pod
	if pod == nil {
		return notReady(databasev1alpha1.ReasonProvisioning, "Waiting for the StatefulSet to create the database pod")
	}
	if !pod.DeletionTimestamp.IsZero() {
		return notReady(databasev1alpha1.ReasonDatabaseUnavailable, fmt.Sprintf("Pod %s is terminating", pod.Name))
	}
	scheduled := podCondition(pod, corev1.PodScheduled)
	if scheduled != nil && scheduled.Status != corev1.ConditionTrue && scheduled.Reason == corev1.PodReasonUnschedulable {
		return notReady(databasev1alpha1.ReasonPodScheduling,
			fmt.Sprintf("Pod %s cannot be scheduled: %s", pod.Name, scheduled.Message))
	}
	if observed.claim.Status.Phase != corev1.ClaimBound {
		return notReady(databasev1alpha1.ReasonStorageProvisioning, fmt.Sprintf("Waiting for PVC %s to be bound", observed.claim.Name))
	}
	if scheduled == nil || scheduled.Status != corev1.ConditionTrue {
		return notReady(databasev1alpha1.ReasonPodScheduling, fmt.Sprintf("Waiting for pod %s to be scheduled", pod.Name))
	}
	return containerAvailability(pod)
}

func containerAvailability(pod *corev1.Pod) conditionState {
	containerStatus := databaseContainerStatus(pod)
	if containerStatus == nil {
		return notReady(databasev1alpha1.ReasonDatabaseStarting, fmt.Sprintf("Waiting for pod %s to start the database container", pod.Name))
	}
	if waiting := containerStatus.State.Waiting; waiting != nil {
		detail := strings.TrimSpace(waiting.Reason + " " + waiting.Message)
		switch {
		case imagePullFailures[waiting.Reason]:
			return notReady(databasev1alpha1.ReasonImagePullFailed,
				fmt.Sprintf("Cannot pull image %s; check that spec.version is a published VillageSQL tag", containerStatus.Image))
		case waiting.Reason == "CrashLoopBackOff":
			return notReady(databasev1alpha1.ReasonDatabaseCrashLooping,
				"Database container keeps exiting; inspect the pod logs")
		case waiting.Reason != "ContainerCreating" && waiting.Reason != "PodInitializing":
			return notReady(databasev1alpha1.ReasonDatabaseUnavailable, "Database container is waiting: "+detail)
		}
		return notReady(databasev1alpha1.ReasonDatabaseStarting, "Database container is being created")
	}
	if containerStatus.State.Running == nil {
		return notReady(databasev1alpha1.ReasonDatabaseUnavailable, "Database container is not running")
	}
	if containerStatus.Started == nil || !*containerStatus.Started {
		return notReady(databasev1alpha1.ReasonDatabaseStarting, "Database server is initializing")
	}
	if !containerStatus.Ready {
		return notReady(databasev1alpha1.ReasonDatabaseUnavailable,
			"Database server is running but is not accepting authenticated connections")
	}
	return conditionState{
		status:  metav1.ConditionTrue,
		reason:  databasev1alpha1.ReasonDatabaseReady,
		message: "Database is accepting authenticated connections",
	}
}

func podCondition(pod *corev1.Pod, conditionType corev1.PodConditionType) *corev1.PodCondition {
	for i := range pod.Status.Conditions {
		if pod.Status.Conditions[i].Type == conditionType {
			return &pod.Status.Conditions[i]
		}
	}
	return nil
}

func databaseContainerStatus(pod *corev1.Pod) *corev1.ContainerStatus {
	for i := range pod.Status.ContainerStatuses {
		if pod.Status.ContainerStatuses[i].Name == containerName {
			return &pod.Status.ContainerStatuses[i]
		}
	}
	return nil
}

func runningVersion(pod *corev1.Pod) string {
	for _, container := range pod.Spec.Containers {
		if container.Name == containerName {
			return strings.TrimPrefix(container.Image, databasev1alpha1.ImageRepository+":")
		}
	}
	return ""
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
