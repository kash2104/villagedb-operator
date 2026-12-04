package controller

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	databasev1alpha1 "github.com/kash2104/villagedb-operator/api/v1alpha1"
)

func newVillageDB(name, namespace string) *databasev1alpha1.VillageDB {
	return &databasev1alpha1.VillageDB{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: databasev1alpha1.VillageDBSpec{
			Version: "mysql-9.7_0.0.8",
			Storage: databasev1alpha1.StorageSpec{Size: resource.MustParse("5Gi")},
		},
	}
}

var _ = Describe("VillageDB Controller", func() {
	It("reconciles an existing VillageDB without error", func() {
		villageDB := newVillageDB("reconcile-basic", "default")
		Expect(k8sClient.Create(ctx, villageDB)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, villageDB)).To(Succeed()) })

		reconciler := &VillageDBReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		_, err := reconciler.Reconcile(ctx, reconcile.Request{
			NamespacedName: types.NamespacedName{Name: villageDB.Name, Namespace: villageDB.Namespace},
		})
		Expect(err).NotTo(HaveOccurred())
	})

	It("ignores a VillageDB that no longer exists", func() {
		reconciler := &VillageDBReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		result, err := reconciler.Reconcile(ctx, reconcile.Request{
			NamespacedName: types.NamespacedName{Name: "does-not-exist", Namespace: "default"},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(reconcile.Result{}))
	})
})
