package controller

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	databasev1alpha1 "github.com/kash2104/villagedb-operator/api/v1alpha1"
)

const (
	unrelatedLabelKey = "app"
	otherNamespace    = "team"
)

func createAndReconcile(name string) (*databasev1alpha1.VillageDB, *VillageDBReconciler) {
	villageDB := newVillageDB(name)
	Expect(k8sClient.Create(ctx, villageDB)).To(Succeed())
	DeferCleanup(func() {
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, villageDB))).To(Succeed())
	})
	reconciler := newTestReconciler()
	reconcileOnce(reconciler, villageDB)
	return villageDB, reconciler
}

func reconcileOnce(reconciler *VillageDBReconciler, villageDB *databasev1alpha1.VillageDB) {
	_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(villageDB)})
	Expect(err).NotTo(HaveOccurred())
}

func fetchVillageDB(villageDB *databasev1alpha1.VillageDB) *databasev1alpha1.VillageDB {
	fetched := &databasev1alpha1.VillageDB{}
	Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(villageDB), fetched)).To(Succeed())
	return fetched
}

func readyCondition(villageDB *databasev1alpha1.VillageDB) *metav1.Condition {
	return meta.FindStatusCondition(fetchVillageDB(villageDB).Status.Conditions, databasev1alpha1.ConditionReady)
}

func key(name string) types.NamespacedName {
	return types.NamespacedName{Name: name, Namespace: testNamespace}
}

var _ = Describe("VillageDB reconciliation", func() {
	It("recreates a deleted Service", func() {
		villageDB, reconciler := createAndReconcile("recreate-service")
		service := &corev1.Service{}
		Expect(k8sClient.Get(ctx, key("recreate-service"), service)).To(Succeed())
		Expect(k8sClient.Delete(ctx, service)).To(Succeed())

		reconcileOnce(reconciler, villageDB)
		recreated := &corev1.Service{}
		Expect(k8sClient.Get(ctx, key("recreate-service"), recreated)).To(Succeed())
		Expect(recreated.UID).NotTo(Equal(service.UID))
		Expect(metav1.IsControlledBy(recreated, villageDB)).To(BeTrue())
	})

	It("reverts drift in supported StatefulSet and Service fields", func() {
		villageDB, reconciler := createAndReconcile("drift")

		statefulSet := &appsv1.StatefulSet{}
		Expect(k8sClient.Get(ctx, key("drift"), statefulSet)).To(Succeed())
		statefulSet.Spec.Replicas = ptr.To[int32](3)
		statefulSet.Spec.Template.Spec.Containers[0].Image = "villagesql/server:tampered"
		Expect(k8sClient.Update(ctx, statefulSet)).To(Succeed())

		service := &corev1.Service{}
		Expect(k8sClient.Get(ctx, key("drift"), service)).To(Succeed())
		service.Spec.Selector = map[string]string{unrelatedLabelKey: "something-else"}
		Expect(k8sClient.Update(ctx, service)).To(Succeed())

		reconcileOnce(reconciler, villageDB)

		Expect(k8sClient.Get(ctx, key("drift"), statefulSet)).To(Succeed())
		Expect(*statefulSet.Spec.Replicas).To(Equal(int32(1)))
		Expect(statefulSet.Spec.Template.Spec.Containers[0].Image).To(Equal("villagesql/server:mysql-9.7_0.0.8"))
		Expect(k8sClient.Get(ctx, key("drift"), service)).To(Succeed())
		Expect(service.Spec.Selector).To(Equal(selectorLabels(villageDB)))
	})

	It("does not write to child resources when nothing has changed", func() {
		villageDB, reconciler := createAndReconcile("idempotent")
		reconcileOnce(reconciler, villageDB)

		versions := map[string]string{}
		objects := map[string]client.Object{
			"statefulset": &appsv1.StatefulSet{},
			"service":     &corev1.Service{},
		}
		for kind, object := range objects {
			Expect(k8sClient.Get(ctx, key("idempotent"), object)).To(Succeed())
			versions[kind] = object.GetResourceVersion()
		}
		statusVersion := fetchVillageDB(villageDB).ResourceVersion

		reconcileOnce(reconciler, villageDB)
		reconcileOnce(reconciler, villageDB)

		for kind, object := range objects {
			Expect(k8sClient.Get(ctx, key("idempotent"), object)).To(Succeed())
			Expect(object.GetResourceVersion()).To(Equal(versions[kind]), "%s was updated without a change", kind)
		}
		Expect(fetchVillageDB(villageDB).ResourceVersion).To(Equal(statusVersion))
	})

	It("reports missing credentials instead of generating a new password", func() {
		villageDB, reconciler := createAndReconcile("missing-credentials")
		secret := &corev1.Secret{}
		Expect(k8sClient.Get(ctx, key("missing-credentials-credentials"), secret)).To(Succeed())
		Expect(k8sClient.Delete(ctx, secret)).To(Succeed())

		reconcileOnce(reconciler, villageDB)

		err := k8sClient.Get(ctx, key("missing-credentials-credentials"), &corev1.Secret{})
		Expect(apierrors.IsNotFound(err)).To(BeTrue(), "the operator must not regenerate the Secret")
		condition := readyCondition(villageDB)
		Expect(condition).NotTo(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionFalse))
		Expect(condition.Reason).To(Equal(databasev1alpha1.ReasonMissingCredentials))
		Expect(fetchVillageDB(villageDB).Status.Phase).To(Equal(databasev1alpha1.PhaseFailed))
	})

	It("adopts a restored credentials Secret that has no controller", func() {
		villageDB, reconciler := createAndReconcile("restored-credentials")
		secret := &corev1.Secret{}
		Expect(k8sClient.Get(ctx, key("restored-credentials-credentials"), secret)).To(Succeed())
		originalPassword := secret.Data[rootPasswordKey]
		Expect(k8sClient.Delete(ctx, secret)).To(Succeed())
		reconcileOnce(reconciler, villageDB)

		restored := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "restored-credentials-credentials", Namespace: testNamespace},
			Data:       map[string][]byte{rootPasswordKey: originalPassword},
		}
		Expect(k8sClient.Create(ctx, restored)).To(Succeed())
		reconcileOnce(reconciler, villageDB)

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(restored), restored)).To(Succeed())
		Expect(metav1.IsControlledBy(restored, villageDB)).To(BeTrue())
		Expect(restored.Labels).To(HaveKeyWithValue("app.kubernetes.io/instance", "restored-credentials"))
		Expect(restored.Data[rootPasswordKey]).To(Equal(originalPassword))
		Expect(readyCondition(villageDB).Reason).NotTo(Equal(databasev1alpha1.ReasonMissingCredentials))
	})

	It("refuses to modify a resource controlled by another owner", func() {
		other := newVillageDB("other-owner")
		Expect(k8sClient.Create(ctx, other)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, other)).To(Succeed()) })

		villageDB := newVillageDB("conflicted")
		Expect(k8sClient.Create(ctx, villageDB)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, villageDB)).To(Succeed()) })

		foreignService := buildService(villageDB)
		foreignService.Spec.Selector = map[string]string{unrelatedLabelKey: "foreign"}
		Expect(controllerutil.SetControllerReference(other, foreignService, k8sClient.Scheme())).To(Succeed())
		Expect(k8sClient.Create(ctx, foreignService)).To(Succeed())

		reconcileOnce(newTestReconciler(), villageDB)

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(foreignService), foreignService)).To(Succeed())
		Expect(foreignService.Spec.Selector).To(Equal(map[string]string{unrelatedLabelKey: "foreign"}))
		Expect(readyCondition(villageDB).Reason).To(Equal(databasev1alpha1.ReasonResourceConflict))
		Expect(fetchVillageDB(villageDB).Status.Phase).To(Equal(databasev1alpha1.PhaseFailed))
	})

	It("keeps resources of different VillageDBs isolated", func() {
		first, _ := createAndReconcile("isolated-a")
		second, _ := createAndReconcile("isolated-b")

		firstSecret, secondSecret := &corev1.Secret{}, &corev1.Secret{}
		Expect(k8sClient.Get(ctx, key("isolated-a-credentials"), firstSecret)).To(Succeed())
		Expect(k8sClient.Get(ctx, key("isolated-b-credentials"), secondSecret)).To(Succeed())
		Expect(firstSecret.Data[rootPasswordKey]).NotTo(Equal(secondSecret.Data[rootPasswordKey]))
		Expect(metav1.IsControlledBy(firstSecret, first)).To(BeTrue())
		Expect(metav1.IsControlledBy(secondSecret, second)).To(BeTrue())

		firstClaim, secondClaim := &corev1.PersistentVolumeClaim{}, &corev1.PersistentVolumeClaim{}
		Expect(k8sClient.Get(ctx, key("isolated-a-data"), firstClaim)).To(Succeed())
		Expect(k8sClient.Get(ctx, key("isolated-b-data"), secondClaim)).To(Succeed())
		Expect(metav1.IsControlledBy(firstClaim, first)).To(BeTrue())
		Expect(metav1.IsControlledBy(secondClaim, second)).To(BeTrue())
	})

	It("maps credentials Secret events to the owning VillageDB name", func() {
		secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "shop-credentials", Namespace: otherNamespace}}
		Expect(villageDBForCredentialsSecret(ctx, secret)).To(ConsistOf(
			reconcile.Request{NamespacedName: types.NamespacedName{Name: "shop", Namespace: otherNamespace}}))

		unrelated := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "registry-token", Namespace: otherNamespace}}
		Expect(villageDBForCredentialsSecret(ctx, unrelated)).To(BeEmpty())
	})
})
