package controller

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	databasev1alpha1 "github.com/kash2104/villagedb-operator/api/v1alpha1"
)

type VillageDBReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=database.villagesql.com,resources=villagedbs,verbs=get;list;watch
// +kubebuilder:rbac:groups=database.villagesql.com,resources=villagedbs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=database.villagesql.com,resources=villagedbs/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create
// +kubebuilder:rbac:groups=apps,resources=statefulsets,verbs=get;list;watch;create

func (r *VillageDBReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	villageDB := &databasev1alpha1.VillageDB{}
	if err := r.Get(ctx, req.NamespacedName, villageDB); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !villageDB.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	if err := r.ensureCredentialsSecret(ctx, villageDB); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.createIfMissing(ctx, villageDB, buildDataClaim(villageDB), &corev1.PersistentVolumeClaim{}); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.createIfMissing(ctx, villageDB, buildStatefulSet(villageDB), &appsv1.StatefulSet{}); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.createIfMissing(ctx, villageDB, buildService(villageDB), &corev1.Service{}); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *VillageDBReconciler) ensureCredentialsSecret(ctx context.Context, villageDB *databasev1alpha1.VillageDB) error {
	existing := &corev1.Secret{}
	err := r.Get(ctx, client.ObjectKey{Namespace: villageDB.Namespace, Name: credentialsSecretName(villageDB)}, existing)
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("getting credentials secret: %w", err)
	}

	rootPassword, err := generatePassword()
	if err != nil {
		return err
	}
	return r.create(ctx, villageDB, buildCredentialsSecret(villageDB, rootPassword))
}

func (r *VillageDBReconciler) createIfMissing(ctx context.Context, villageDB *databasev1alpha1.VillageDB, desired client.Object, existing client.Object) error {
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("getting %T %s: %w", desired, desired.GetName(), err)
	}
	return r.create(ctx, villageDB, desired)
}

func (r *VillageDBReconciler) create(ctx context.Context, villageDB *databasev1alpha1.VillageDB, desired client.Object) error {
	if err := controllerutil.SetControllerReference(villageDB, desired, r.Scheme); err != nil {
		return fmt.Errorf("setting owner reference on %T %s: %w", desired, desired.GetName(), err)
	}
	if err := r.Create(ctx, desired); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil
		}
		return fmt.Errorf("creating %T %s: %w", desired, desired.GetName(), err)
	}
	logf.FromContext(ctx).Info("Created resource", "kind", fmt.Sprintf("%T", desired), "resource", desired.GetName())
	return nil
}

func (r *VillageDBReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&databasev1alpha1.VillageDB{}).
		Named("villagedb").
		Complete(r)
}
