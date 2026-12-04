package controller

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/controller-runtime/pkg/client"

	databasev1alpha1 "github.com/kash2104/villagedb-operator/api/v1alpha1"
)

var _ = Describe("VillageDB API validation", func() {
	It("accepts the sample specification", func() {
		villageDB := newVillageDB("validation-sample", "default")
		Expect(k8sClient.Create(ctx, villageDB)).To(Succeed())
		Expect(k8sClient.Delete(ctx, villageDB)).To(Succeed())
	})

	DescribeTable("rejects invalid specifications",
		func(mutate func(*databasev1alpha1.VillageDB), expectedMessage string) {
			villageDB := newVillageDB("validation-invalid", "default")
			mutate(villageDB)
			err := k8sClient.Create(ctx, villageDB)
			Expect(apierrors.IsInvalid(err)).To(BeTrue(), "expected Invalid error, got %v", err)
			Expect(err.Error()).To(ContainSubstring(expectedMessage))
		},
		Entry("empty version", func(v *databasev1alpha1.VillageDB) { v.Spec.Version = "" }, "spec.version"),
		Entry("latest tag", func(v *databasev1alpha1.VillageDB) { v.Spec.Version = "latest" }, "not latest"),
		Entry("tag with slash", func(v *databasev1alpha1.VillageDB) { v.Spec.Version = "a/b" }, "should match"),
		Entry("storage below 1Gi", func(v *databasev1alpha1.VillageDB) {
			v.Spec.Storage.Size = resource.MustParse("512Mi")
		}, "at least 1Gi"),
	)

	It("rejects changes to immutable fields", func() {
		villageDB := newVillageDB("validation-immutable", "default")
		Expect(k8sClient.Create(ctx, villageDB)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, villageDB)).To(Succeed()) })

		versionChange := villageDB.DeepCopy()
		versionChange.Spec.Version = "mysql-9.7_0.0.9"
		Expect(k8sClient.Patch(ctx, versionChange, client.MergeFrom(villageDB))).To(
			MatchError(ContainSubstring("database upgrades are not supported")))

		sizeChange := villageDB.DeepCopy()
		sizeChange.Spec.Storage.Size = resource.MustParse("10Gi")
		Expect(k8sClient.Patch(ctx, sizeChange, client.MergeFrom(villageDB))).To(
			MatchError(ContainSubstring("storage expansion is not supported")))
	})

	It("persists status through the status subresource only", func() {
		villageDB := newVillageDB("validation-status", "default")
		Expect(k8sClient.Create(ctx, villageDB)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, villageDB)).To(Succeed()) })

		villageDB.Status.Phase = databasev1alpha1.PhasePending
		villageDB.Status.Endpoint = "validation-status.default.svc.cluster.local:3306"
		Expect(k8sClient.Status().Update(ctx, villageDB)).To(Succeed())

		fetched := &databasev1alpha1.VillageDB{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(villageDB), fetched)).To(Succeed())
		Expect(fetched.Status.Phase).To(Equal(databasev1alpha1.PhasePending))
		Expect(fetched.Status.Endpoint).To(Equal(villageDB.Status.Endpoint))
	})
})
