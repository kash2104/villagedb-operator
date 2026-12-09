package controller

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"

	databasev1alpha1 "github.com/kash2104/villagedb-operator/api/v1alpha1"
)

type podOption func(*corev1.Pod)

func scheduled(pod *corev1.Pod) {
	pod.Status.Conditions = append(pod.Status.Conditions, corev1.PodCondition{Type: corev1.PodScheduled, Status: corev1.ConditionTrue})
}

func unschedulable(pod *corev1.Pod) {
	pod.Status.Conditions = append(pod.Status.Conditions, corev1.PodCondition{
		Type: corev1.PodScheduled, Status: corev1.ConditionFalse,
		Reason: corev1.PodReasonUnschedulable, Message: "0/1 nodes are available: 1 Insufficient memory.",
	})
}

func waiting(reason string) podOption {
	return func(pod *corev1.Pod) {
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
			Name: containerName, RestartCount: 4, Image: "villagesql/server:mysql-9.7_0.0.8",
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}},
		}}
	}
}

func running(started, ready bool) podOption {
	return func(pod *corev1.Pod) {
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
			Name: containerName, Started: ptr.To(started), Ready: ready,
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		}}
	}
}

func terminating(pod *corev1.Pod) {
	pod.DeletionTimestamp = &metav1.Time{Time: time.Now()}
}

func observedWith(claimPhase corev1.PersistentVolumeClaimPhase, options ...podOption) *observedResources {
	villageDB := sampleVillageDB()
	claim := buildDataClaim(villageDB)
	claim.Status.Phase = claimPhase
	observed := &observedResources{claim: claim, statefulSet: buildStatefulSet(villageDB)}
	if options == nil {
		return observed
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: databasePodName(villageDB), Namespace: villageDB.Namespace},
		Spec:       buildPodSpec(villageDB),
	}
	for _, option := range options {
		option(pod)
	}
	observed.pod = pod
	return observed
}

func TestComputeStatusTransitions(t *testing.T) {
	cases := []struct {
		name              string
		observed          *observedResources
		expectedPhase     databasev1alpha1.VillageDBPhase
		expectedReason    string
		expectedAvailable metav1.ConditionStatus
	}{
		{"resources not created", &observedResources{}, databasev1alpha1.PhasePending, databasev1alpha1.ReasonProvisioning, metav1.ConditionFalse},
		{"pod not created", observedWith(corev1.ClaimPending), databasev1alpha1.PhasePending, databasev1alpha1.ReasonProvisioning, metav1.ConditionFalse},
		{"waiting for first consumer binding", observedWith(corev1.ClaimPending, func(*corev1.Pod) {}), databasev1alpha1.PhasePending, databasev1alpha1.ReasonStorageProvisioning, metav1.ConditionFalse},
		{"unschedulable", observedWith(corev1.ClaimPending, unschedulable), databasev1alpha1.PhasePending, databasev1alpha1.ReasonPodScheduling, metav1.ConditionFalse},
		{"claim bound but not scheduled", observedWith(corev1.ClaimBound, func(*corev1.Pod) {}), databasev1alpha1.PhasePending, databasev1alpha1.ReasonPodScheduling, metav1.ConditionFalse},
		{"container creating", observedWith(corev1.ClaimBound, scheduled, waiting("ContainerCreating")), databasev1alpha1.PhasePending, databasev1alpha1.ReasonDatabaseStarting, metav1.ConditionFalse},
		{"database initializing", observedWith(corev1.ClaimBound, scheduled, running(false, false)), databasev1alpha1.PhasePending, databasev1alpha1.ReasonDatabaseStarting, metav1.ConditionFalse},
		{"database rejecting authentication", observedWith(corev1.ClaimBound, scheduled, running(true, false)), databasev1alpha1.PhasePending, databasev1alpha1.ReasonDatabaseUnavailable, metav1.ConditionFalse},
		{"database ready", observedWith(corev1.ClaimBound, scheduled, running(true, true)), databasev1alpha1.PhaseRunning, databasev1alpha1.ReasonDatabaseReady, metav1.ConditionTrue},
		{"pod terminating", observedWith(corev1.ClaimBound, scheduled, running(true, true), terminating), databasev1alpha1.PhasePending, databasev1alpha1.ReasonDatabaseUnavailable, metav1.ConditionFalse},
		{"image pull failure", observedWith(corev1.ClaimBound, scheduled, waiting("ImagePullBackOff")), databasev1alpha1.PhaseFailed, databasev1alpha1.ReasonImagePullFailed, metav1.ConditionFalse},
		{"crash loop", observedWith(corev1.ClaimBound, scheduled, waiting("CrashLoopBackOff")), databasev1alpha1.PhaseFailed, databasev1alpha1.ReasonDatabaseCrashLooping, metav1.ConditionFalse},
		{"secret missing at container start", observedWith(corev1.ClaimBound, scheduled, waiting("CreateContainerConfigError")), databasev1alpha1.PhasePending, databasev1alpha1.ReasonDatabaseUnavailable, metav1.ConditionFalse},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			status := computeStatus(sampleVillageDB(), testCase.observed, nil)
			if status.Phase != testCase.expectedPhase {
				t.Errorf("phase = %s, want %s", status.Phase, testCase.expectedPhase)
			}
			ready := meta.FindStatusCondition(status.Conditions, databasev1alpha1.ConditionReady)
			if ready == nil || ready.Reason != testCase.expectedReason {
				t.Errorf("ready condition = %+v, want reason %s", ready, testCase.expectedReason)
			}
			available := meta.FindStatusCondition(status.Conditions, databasev1alpha1.ConditionAvailable)
			if available == nil || available.Status != testCase.expectedAvailable {
				t.Errorf("available condition = %+v, want %s", available, testCase.expectedAvailable)
			}
			if status.Endpoint != "demo-db.apps.svc.cluster.local:3306" {
				t.Errorf("endpoint = %q", status.Endpoint)
			}
		})
	}
}

func TestComputeStatusSetsObservedVersionOnlyWhenAvailable(t *testing.T) {
	villageDB := sampleVillageDB()
	starting := computeStatus(villageDB, observedWith(corev1.ClaimBound, scheduled, running(false, false)), nil)
	if starting.ObservedVersion != "" {
		t.Errorf("observed version = %q before the database is available", starting.ObservedVersion)
	}
	ready := computeStatus(villageDB, observedWith(corev1.ClaimBound, scheduled, running(true, true)), nil)
	if ready.ObservedVersion != testVersion {
		t.Errorf("observed version = %q, want mysql-9.7_0.0.8", ready.ObservedVersion)
	}
}

func TestBlockerOverridesReadyButNotAvailable(t *testing.T) {
	observed := observedWith(corev1.ClaimBound, scheduled, running(true, true))
	observed.blockers = []*blockedError{{reason: databasev1alpha1.ReasonMissingCredentials, message: "secret missing"}}

	status := computeStatus(sampleVillageDB(), observed, nil)
	if status.Phase != databasev1alpha1.PhaseFailed {
		t.Errorf("phase = %s, want Failed", status.Phase)
	}
	if !meta.IsStatusConditionTrue(status.Conditions, databasev1alpha1.ConditionAvailable) {
		t.Error("a running database must stay Available while credentials are missing")
	}
	ready := meta.FindStatusCondition(status.Conditions, databasev1alpha1.ConditionReady)
	if ready.Status != metav1.ConditionFalse || ready.Reason != databasev1alpha1.ReasonMissingCredentials {
		t.Errorf("ready = %+v, want False/MissingCredentials", ready)
	}
}

func TestReconcileErrorsAreClassified(t *testing.T) {
	ready := sampleVillageDB()
	ready.Status = *computeStatus(ready, observedWith(corev1.ClaimBound, scheduled, running(true, true)), nil)

	transient := fmt.Errorf("creating service: %w", apierrors.NewServiceUnavailable("etcd timeout"))
	status := computeStatus(ready, &observedResources{}, transient)
	if status.Phase != databasev1alpha1.PhasePending {
		t.Errorf("transient error phase = %s, want Pending", status.Phase)
	}
	readyCondition := meta.FindStatusCondition(status.Conditions, databasev1alpha1.ConditionReady)
	if readyCondition.Reason != databasev1alpha1.ReasonResourceCreationFailed {
		t.Errorf("ready reason = %s, want ResourceCreationFailed", readyCondition.Reason)
	}
	if !meta.IsStatusConditionTrue(status.Conditions, databasev1alpha1.ConditionAvailable) {
		t.Error("a transient API error must not change the Available condition")
	}

	invalid := apierrors.NewInvalid(schema.GroupKind{Kind: "StatefulSet"}, "demo-db", nil)
	if computeStatus(ready, &observedResources{}, invalid).Phase != databasev1alpha1.PhaseFailed {
		t.Error("an Invalid API error must be reported as Failed")
	}
	if computeStatus(ready, &observedResources{}, errors.New("connection refused")).Phase != databasev1alpha1.PhasePending {
		t.Error("a generic error must be reported as Pending")
	}
}

func TestConditionTransitionTimeOnlyChangesOnTransition(t *testing.T) {
	villageDB := sampleVillageDB()
	observed := observedWith(corev1.ClaimBound, scheduled, running(true, true))
	villageDB.Status = *computeStatus(villageDB, observed, nil)
	past := metav1.NewTime(time.Now().Add(-time.Hour).Truncate(time.Second))
	for i := range villageDB.Status.Conditions {
		villageDB.Status.Conditions[i].LastTransitionTime = past
	}

	unchanged := computeStatus(villageDB, observed, nil)
	if got := meta.FindStatusCondition(unchanged.Conditions, databasev1alpha1.ConditionReady).LastTransitionTime; !got.Equal(&past) {
		t.Errorf("transition time changed without a transition: %v", got)
	}

	notReadyStatus := computeStatus(villageDB, observedWith(corev1.ClaimBound, scheduled, running(true, false)), nil)
	if got := meta.FindStatusCondition(notReadyStatus.Conditions, databasev1alpha1.ConditionReady).LastTransitionTime; got.Equal(&past) {
		t.Error("transition time must change when Ready flips")
	}
}

func TestVillageDBForPod(t *testing.T) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: sampleName + "-0", Namespace: sampleNamespace,
		Labels: map[string]string{instanceLabel: sampleName, managedByLabel: managedByLabelValue},
	}}
	requests := villageDBForPod(t.Context(), pod)
	if len(requests) != 1 || requests[0].Name != sampleName || requests[0].Namespace != sampleNamespace {
		t.Errorf("requests = %v, want apps/demo-db", requests)
	}
	pod.Labels[managedByLabel] = "someone-else"
	if requests := villageDBForPod(t.Context(), pod); len(requests) != 0 {
		t.Errorf("pods not managed by the operator must be ignored, got %v", requests)
	}
}

func TestImagePullMessageIsStableAcrossKubeletRetries(t *testing.T) {
	villageDB := sampleVillageDB()
	pulling := computeStatus(villageDB, observedWith(corev1.ClaimBound, scheduled, waiting("ErrImagePull")), nil)
	backingOff := computeStatus(villageDB, observedWith(corev1.ClaimBound, scheduled, waiting("ImagePullBackOff")), nil)
	first := meta.FindStatusCondition(pulling.Conditions, databasev1alpha1.ConditionReady)
	second := meta.FindStatusCondition(backingOff.Conditions, databasev1alpha1.ConditionReady)
	if first.Message != second.Message {
		t.Errorf("message changes between kubelet retries, causing status churn: %q vs %q", first.Message, second.Message)
	}
	if !strings.Contains(first.Message, "villagesql/server:mysql-9.7_0.0.8") {
		t.Errorf("message should name the image, got %q", first.Message)
	}
}
