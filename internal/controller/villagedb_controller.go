package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	databasev1alpha1 "github.com/kash2104/villagedb-operator/api/v1alpha1"
)

const conflictRequeueDelay = time.Second

type VillageDBReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder events.EventRecorder
}

type blockedError struct {
	reason  string
	message string
}

func (e *blockedError) Error() string {
	return e.message
}

type observedResources struct {
	claim       *corev1.PersistentVolumeClaim
	statefulSet *appsv1.StatefulSet
	pod         *corev1.Pod
	blockers    []*blockedError
}

// +kubebuilder:rbac:groups=database.villagesql.com,resources=villagedbs,verbs=get;list;watch
// +kubebuilder:rbac:groups=database.villagesql.com,resources=villagedbs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=database.villagesql.com,resources=villagedbs/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=apps,resources=statefulsets,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

func (r *VillageDBReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	villageDB := &databasev1alpha1.VillageDB{}
	if err := r.Get(ctx, req.NamespacedName, villageDB); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !villageDB.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	observed, reconcileErr := r.reconcileResources(ctx, villageDB)
	if apierrors.IsConflict(reconcileErr) {
		return ctrl.Result{RequeueAfter: conflictRequeueDelay}, nil
	}
	statusErr := r.updateStatus(ctx, villageDB, computeStatus(villageDB, observed, reconcileErr))
	if reconcileErr == nil && apierrors.IsConflict(statusErr) {
		return ctrl.Result{RequeueAfter: conflictRequeueDelay}, nil
	}
	return ctrl.Result{}, errors.Join(reconcileErr, statusErr)
}

func (r *VillageDBReconciler) reconcileResources(ctx context.Context, villageDB *databasev1alpha1.VillageDB) (*observedResources, error) {
	observed := &observedResources{}

	claim, err := r.getDataClaim(ctx, villageDB)
	if err != nil {
		return observed, err
	}

	if err := r.ensureCredentialsSecret(ctx, villageDB, claim != nil); err != nil {
		if !recordBlocker(observed, err) {
			return observed, err
		}
	}

	observed.claim, err = r.ensureDataClaim(ctx, villageDB, claim)
	if err != nil && !recordBlocker(observed, err) {
		return observed, err
	}

	observed.statefulSet, err = r.ensureStatefulSet(ctx, villageDB)
	if err != nil && !recordBlocker(observed, err) {
		return observed, err
	}

	if err := r.ensureService(ctx, villageDB); err != nil && !recordBlocker(observed, err) {
		return observed, err
	}

	observed.pod, err = r.getDatabasePod(ctx, villageDB)
	return observed, err
}

func (r *VillageDBReconciler) getDatabasePod(ctx context.Context, villageDB *databasev1alpha1.VillageDB) (*corev1.Pod, error) {
	pod := &corev1.Pod{}
	err := r.Get(ctx, client.ObjectKey{Namespace: villageDB.Namespace, Name: databasePodName(villageDB)}, pod)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("getting database pod: %w", err)
	}
	return pod, nil
}

func recordBlocker(observed *observedResources, err error) bool {
	var blocked *blockedError
	if !errors.As(err, &blocked) {
		return false
	}
	observed.blockers = append(observed.blockers, blocked)
	return true
}

func (r *VillageDBReconciler) getDataClaim(ctx context.Context, villageDB *databasev1alpha1.VillageDB) (*corev1.PersistentVolumeClaim, error) {
	claim := &corev1.PersistentVolumeClaim{}
	err := r.Get(ctx, client.ObjectKey{Namespace: villageDB.Namespace, Name: dataClaimName(villageDB)}, claim)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("getting data claim: %w", err)
	}
	return claim, nil
}

func (r *VillageDBReconciler) ensureCredentialsSecret(ctx context.Context, villageDB *databasev1alpha1.VillageDB, storageExists bool) error {
	secret := &corev1.Secret{}
	err := r.Get(ctx, client.ObjectKey{Namespace: villageDB.Namespace, Name: credentialsSecretName(villageDB)}, secret)
	if err == nil {
		if err := r.ensureControlledBy(ctx, villageDB, secret); err != nil {
			return err
		}
		if len(secret.Data[rootPasswordKey]) == 0 {
			return &blockedError{
				reason:  databasev1alpha1.ReasonInvalidCredentials,
				message: fmt.Sprintf("Secret %s has no %s value", secret.Name, rootPasswordKey),
			}
		}
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("getting credentials secret: %w", err)
	}
	if storageExists {
		return &blockedError{
			reason: databasev1alpha1.ReasonMissingCredentials,
			message: fmt.Sprintf("Secret %s is missing but PVC %s already exists; the database password is stored in the "+
				"data directory, so a new password will not be generated. Restore the Secret with the original %s.",
				credentialsSecretName(villageDB), dataClaimName(villageDB), rootPasswordKey),
		}
	}

	rootPassword, err := generatePassword()
	if err != nil {
		return err
	}
	return r.create(ctx, villageDB, buildCredentialsSecret(villageDB, rootPassword))
}

func (r *VillageDBReconciler) ensureDataClaim(ctx context.Context, villageDB *databasev1alpha1.VillageDB, claim *corev1.PersistentVolumeClaim) (*corev1.PersistentVolumeClaim, error) {
	if claim == nil {
		desired := buildDataClaim(villageDB)
		if err := r.create(ctx, villageDB, desired); err != nil {
			return nil, err
		}
		if villageDB.Status.ObservedVersion != "" {
			r.Recorder.Eventf(villageDB, desired, corev1.EventTypeWarning, "StorageRecreated", "CreateClaim",
				"PVC %s was missing and has been recreated empty; previous database contents are not recoverable by the operator",
				desired.Name)
		}
		return desired, nil
	}
	if err := r.ensureControlledBy(ctx, villageDB, claim); err != nil {
		return claim, err
	}
	if !claim.DeletionTimestamp.IsZero() {
		return claim, &blockedError{
			reason:  databasev1alpha1.ReasonStorageMissing,
			message: fmt.Sprintf("PVC %s is being deleted; it will be recreated once deletion completes", claim.Name),
		}
	}
	requested := claim.Spec.Resources.Requests[corev1.ResourceStorage]
	if requested.Cmp(villageDB.Spec.Storage.Size) != 0 {
		return claim, &blockedError{
			reason: databasev1alpha1.ReasonStorageMismatch,
			message: fmt.Sprintf("PVC %s requests %s but spec.storage.size is %s; storage resizing is not supported",
				claim.Name, requested.String(), villageDB.Spec.Storage.Size.String()),
		}
	}
	return claim, nil
}

func (r *VillageDBReconciler) ensureStatefulSet(ctx context.Context, villageDB *databasev1alpha1.VillageDB) (*appsv1.StatefulSet, error) {
	desired := buildStatefulSet(villageDB)
	existing := &appsv1.StatefulSet{}
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	if apierrors.IsNotFound(err) {
		return desired, r.create(ctx, villageDB, desired)
	}
	if err != nil {
		return nil, fmt.Errorf("getting statefulset: %w", err)
	}
	if err := r.ensureControlledBy(ctx, villageDB, existing); err != nil {
		return existing, err
	}
	if !equality.Semantic.DeepEqual(existing.Spec.Selector, desired.Spec.Selector) ||
		existing.Spec.ServiceName != desired.Spec.ServiceName {
		return existing, &blockedError{
			reason: databasev1alpha1.ReasonResourceConflict,
			message: fmt.Sprintf("StatefulSet %s has an immutable selector or serviceName that differs from the desired "+
				"state; delete the StatefulSet to let the operator recreate it", existing.Name),
		}
	}
	return existing, r.updateIfChanged(ctx, existing, func() { applyStatefulSetSpec(existing, desired) })
}

func (r *VillageDBReconciler) ensureService(ctx context.Context, villageDB *databasev1alpha1.VillageDB) error {
	desired := buildService(villageDB)
	existing := &corev1.Service{}
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	if apierrors.IsNotFound(err) {
		return r.create(ctx, villageDB, desired)
	}
	if err != nil {
		return fmt.Errorf("getting service: %w", err)
	}
	if err := r.ensureControlledBy(ctx, villageDB, existing); err != nil {
		return err
	}
	return r.updateIfChanged(ctx, existing, func() { applyServiceSpec(existing, desired) })
}

func (r *VillageDBReconciler) updateIfChanged(ctx context.Context, existing client.Object, mutate func()) error {
	before := existing.DeepCopyObject()
	mutate()
	if equality.Semantic.DeepEqual(before, existing) {
		return nil
	}
	if err := r.Update(ctx, existing); err != nil {
		return fmt.Errorf("updating %T %s: %w", existing, existing.GetName(), err)
	}
	logf.FromContext(ctx).Info("Updated resource to match desired state", "kind", fmt.Sprintf("%T", existing), "resource", existing.GetName())
	return nil
}

func (r *VillageDBReconciler) ensureControlledBy(ctx context.Context, villageDB *databasev1alpha1.VillageDB, object client.Object) error {
	if metav1.IsControlledBy(object, villageDB) {
		return nil
	}
	if owner := metav1.GetControllerOf(object); owner != nil {
		return &blockedError{
			reason: databasev1alpha1.ReasonResourceConflict,
			message: fmt.Sprintf("%T %s is controlled by %s %s; refusing to adopt or modify it",
				object, object.GetName(), owner.Kind, owner.Name),
		}
	}
	if err := controllerutil.SetControllerReference(villageDB, object, r.Scheme); err != nil {
		return fmt.Errorf("setting owner reference on %T %s: %w", object, object.GetName(), err)
	}
	object.SetLabels(applyLabels(object.GetLabels(), commonLabels(villageDB)))
	if err := r.Update(ctx, object); err != nil {
		return fmt.Errorf("adopting %T %s: %w", object, object.GetName(), err)
	}
	logf.FromContext(ctx).Info("Adopted existing resource", "kind", fmt.Sprintf("%T", object), "resource", object.GetName())
	return nil
}

func (r *VillageDBReconciler) create(ctx context.Context, villageDB *databasev1alpha1.VillageDB, desired client.Object) error {
	if err := controllerutil.SetControllerReference(villageDB, desired, r.Scheme); err != nil {
		return fmt.Errorf("setting owner reference on %T %s: %w", desired, desired.GetName(), err)
	}
	if err := r.Create(ctx, desired); err != nil {
		return fmt.Errorf("creating %T %s: %w", desired, desired.GetName(), err)
	}
	logf.FromContext(ctx).Info("Created resource", "kind", fmt.Sprintf("%T", desired), "resource", desired.GetName())
	return nil
}

func (r *VillageDBReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&databasev1alpha1.VillageDB{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(villageDBForCredentialsSecret)).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&appsv1.StatefulSet{}).
		Owns(&corev1.Service{}).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(villageDBForPod)).
		Named("villagedb").
		Complete(r)
}

func villageDBForCredentialsSecret(_ context.Context, secret client.Object) []reconcile.Request {
	name, found := strings.CutSuffix(secret.GetName(), credentialsSecretSuffix)
	if !found || name == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: client.ObjectKey{Namespace: secret.GetNamespace(), Name: name}}}
}

func villageDBForPod(_ context.Context, pod client.Object) []reconcile.Request {
	name := pod.GetLabels()[instanceLabel]
	if name == "" || pod.GetLabels()[managedByLabel] != managedByLabelValue {
		return nil
	}
	return []reconcile.Request{{NamespacedName: client.ObjectKey{Namespace: pod.GetNamespace(), Name: name}}}
}

func CacheOptions() cache.Options {
	return cache.Options{
		ByObject: map[client.Object]cache.ByObject{
			&corev1.Pod{}: {Label: labels.SelectorFromSet(labels.Set{managedByLabel: managedByLabelValue})},
		},
	}
}
