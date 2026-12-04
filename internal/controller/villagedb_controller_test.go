package controller

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	databasev1alpha1 "github.com/kash2104/villagedb-operator/api/v1alpha1"
)

const (
	testVersion   = "mysql-9.7_0.0.8"
	testNamespace = "default"
)

func newVillageDB(name string) *databasev1alpha1.VillageDB {
	return &databasev1alpha1.VillageDB{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
		Spec: databasev1alpha1.VillageDBSpec{
			Version: testVersion,
			Storage: databasev1alpha1.StorageSpec{Size: resource.MustParse("5Gi")},
		},
	}
}

var _ = Describe("VillageDB Controller", func() {
	It("reconciles an existing VillageDB without error", func() {
		villageDB := newVillageDB("reconcile-basic")
		Expect(k8sClient.Create(ctx, villageDB)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, villageDB)).To(Succeed()) })

		reconciler := newTestReconciler()
		_, err := reconciler.Reconcile(ctx, reconcile.Request{
			NamespacedName: types.NamespacedName{Name: villageDB.Name, Namespace: villageDB.Namespace},
		})
		Expect(err).NotTo(HaveOccurred())
	})

	It("provisions owned resources and reuses the generated password", func() {
		villageDB := newVillageDB("provision")
		Expect(k8sClient.Create(ctx, villageDB)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, villageDB)).To(Succeed()) })

		reconciler := newTestReconciler()
		request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(villageDB)}
		_, err := reconciler.Reconcile(ctx, request)
		Expect(err).NotTo(HaveOccurred())

		owned := map[string]client.Object{
			"provision-credentials": &corev1.Secret{},
			"provision-data":        &corev1.PersistentVolumeClaim{},
			"provision":             &appsv1.StatefulSet{},
		}
		for name, object := range owned {
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: testNamespace}, object)).To(Succeed())
			Expect(metav1.IsControlledBy(object, villageDB)).To(BeTrue(), "%T %s must be controlled by the VillageDB", object, name)
		}
		service := &corev1.Service{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "provision", Namespace: testNamespace}, service)).To(Succeed())
		Expect(metav1.IsControlledBy(service, villageDB)).To(BeTrue())

		secret := owned["provision-credentials"].(*corev1.Secret)
		originalPassword := string(secret.Data[rootPasswordKey])
		Expect(originalPassword).To(HaveLen(passwordLength))

		_, err = reconciler.Reconcile(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(secret), secret)).To(Succeed())
		Expect(string(secret.Data[rootPasswordKey])).To(Equal(originalPassword))
	})

	It("ignores a VillageDB that no longer exists", func() {
		reconciler := newTestReconciler()
		result, err := reconciler.Reconcile(ctx, reconcile.Request{
			NamespacedName: types.NamespacedName{Name: "does-not-exist", Namespace: testNamespace},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(reconcile.Result{}))
	})
})

func newTestReconciler() *VillageDBReconciler {
	return &VillageDBReconciler{
		Client:   k8sClient,
		Scheme:   k8sClient.Scheme(),
		Recorder: events.NewFakeRecorder(100),
	}
}
