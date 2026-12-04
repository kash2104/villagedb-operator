package controller

import (
	"context"

	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	databasev1alpha1 "github.com/kash2104/villagedb-operator/api/v1alpha1"
)

type VillageDBReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=database.villagesql.com,resources=villagedbs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=database.villagesql.com,resources=villagedbs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=database.villagesql.com,resources=villagedbs/finalizers,verbs=update

func (r *VillageDBReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	_ = logf.FromContext(ctx)

	return ctrl.Result{}, nil
}

func (r *VillageDBReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&databasev1alpha1.VillageDB{}).
		Named("villagedb").
		Complete(r)
}
