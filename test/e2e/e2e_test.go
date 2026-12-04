//go:build e2e

package e2e

import (
	"fmt"
	"os/exec"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kash2104/villagedb-operator/test/utils"
)

func kubectl(args ...string) (string, error) {
	output, err := utils.Run(exec.Command("kubectl", args...))
	return strings.TrimSpace(output), err
}

func kubectlApply(manifest string) error {
	cmd := exec.Command("kubectl", "apply", "-f", "-")
	cmd.Stdin = strings.NewReader(manifest)
	_, err := utils.Run(cmd)
	return err
}

func get(resource, jsonPath string) string {
	output, err := kubectl("-n", testNamespace, "get", resource, "-o", "jsonpath="+jsonPath)
	if err != nil {
		return ""
	}
	return output
}

func exists(resource string) bool {
	_, err := kubectl("-n", testNamespace, "get", resource)
	return err == nil
}

func readyReason(name string) string {
	return get("villagedb/"+name, `{.status.conditions[?(@.type=="Ready")].status}/{.status.conditions[?(@.type=="Ready")].reason}`)
}

func villageDBManifest(name, size string) string {
	return fmt.Sprintf(`apiVersion: database.villagesql.com/v1alpha1
kind: VillageDB
metadata:
  name: %s
  namespace: %s
spec:
  version: mysql-9.7_0.0.8
  storage:
    size: %s
`, name, testNamespace, size)
}

func runSQL(villageDB, statement string) (string, error) {
	const podName = "sql-client"
	_, _ = kubectl("-n", testNamespace, "delete", "pod", podName, "--ignore-not-found", "--wait=true")
	manifest := fmt.Sprintf(`apiVersion: v1
kind: Pod
metadata:
  name: %[1]s
  namespace: %[2]s
spec:
  restartPolicy: Never
  containers:
  - name: client
    image: %[3]s
    command: ["sh", "-c", "MYSQL_PWD=\"$ROOT_PASSWORD\" mysql -h %[4]s.%[2]s.svc.cluster.local -P 3306 -uroot -N -e \"$STATEMENT\""]
    env:
    - name: STATEMENT
      value: %[5]q
    - name: ROOT_PASSWORD
      valueFrom:
        secretKeyRef:
          name: %[4]s-credentials
          key: MYSQL_ROOT_PASSWORD
`, podName, testNamespace, databaseImage, villageDB, statement)
	if err := kubectlApply(manifest); err != nil {
		return "", err
	}
	defer func() { _, _ = kubectl("-n", testNamespace, "delete", "pod", podName, "--wait=false") }()
	if _, err := kubectl("-n", testNamespace, "wait", "pod/"+podName,
		"--for=jsonpath={.status.phase}=Succeeded", "--timeout=2m"); err != nil {
		logs, _ := kubectl("-n", testNamespace, "logs", podName)
		return logs, err
	}
	return kubectl("-n", testNamespace, "logs", podName)
}

var _ = Describe("VillageDB lifecycle", Ordered, func() {
	AfterEach(func() {
		if CurrentSpecReport().Failed() {
			output, _ := kubectl("-n", testNamespace, "get", "villagedb,statefulset,service,secret,pvc,pod,events", "-o", "wide")
			_, _ = fmt.Fprintf(GinkgoWriter, "namespace state:\n%s\n", output)
			logs, _ := kubectl("-n", managerNamespace, "logs", "deployment/villagesql-operator-controller-manager", "--tail=100")
			_, _ = fmt.Fprintf(GinkgoWriter, "operator logs:\n%s\n", logs)
		}
	})

	It("provisions a database that accepts SQL connections", func() {
		Expect(kubectlApply(villageDBManifest("demo-db", "5Gi"))).To(Succeed())

		Eventually(func() string { return get("villagedb/demo-db", "{.status.phase}") }).Should(Equal("Running"))
		Expect(readyReason("demo-db")).To(Equal("True/DatabaseReady"))
		Expect(get("villagedb/demo-db", "{.status.endpoint}")).To(Equal("demo-db." + testNamespace + ".svc.cluster.local:3306"))
		Expect(get("villagedb/demo-db", "{.status.observedVersion}")).To(Equal("mysql-9.7_0.0.8"))

		for _, resource := range []string{"secret/demo-db-credentials", "pvc/demo-db-data", "statefulset/demo-db", "service/demo-db"} {
			Expect(get(resource, "{.metadata.ownerReferences[0].kind}/{.metadata.ownerReferences[0].name}")).To(
				Equal("VillageDB/demo-db"), "%s must be owned by the VillageDB", resource)
		}
		Expect(get("pod/demo-db-0", "{.spec.volumes[0].persistentVolumeClaim.claimName}")).To(Equal("demo-db-data"))

		output, err := runSQL("demo-db", "CREATE DATABASE app; CREATE TABLE app.notes (body VARCHAR(64)); INSERT INTO app.notes VALUES ('persisted'); SELECT body FROM app.notes")
		Expect(err).NotTo(HaveOccurred(), output)
		Expect(output).To(Equal("persisted"))
	})

	It("recovers after the database pod is deleted", func() {
		originalUID := get("pod/demo-db-0", "{.metadata.uid}")
		_, err := kubectl("-n", testNamespace, "delete", "pod", "demo-db-0", "--wait=false")
		Expect(err).NotTo(HaveOccurred())

		Eventually(func() string { return get("pod/demo-db-0", "{.metadata.uid}") }).ShouldNot(Or(Equal(originalUID), BeEmpty()))
		Eventually(func() string { return readyReason("demo-db") }).Should(Equal("True/DatabaseReady"))

		output, err := runSQL("demo-db", "SELECT body FROM app.notes")
		Expect(err).NotTo(HaveOccurred(), output)
		Expect(output).To(Equal("persisted"))
	})

	It("recreates a deleted Service", func() {
		originalUID := get("service/demo-db", "{.metadata.uid}")
		_, err := kubectl("-n", testNamespace, "delete", "service", "demo-db")
		Expect(err).NotTo(HaveOccurred())

		Eventually(func() string { return get("service/demo-db", "{.metadata.uid}") }).ShouldNot(Or(Equal(originalUID), BeEmpty()))
		output, err := runSQL("demo-db", "SELECT 1")
		Expect(err).NotTo(HaveOccurred(), output)
		Expect(output).To(Equal("1"))
	})

	It("reports missing credentials instead of generating a new password and recovers when restored", func() {
		password := get("secret/demo-db-credentials", "{.data.MYSQL_ROOT_PASSWORD}")
		Expect(password).NotTo(BeEmpty())
		_, err := kubectl("-n", testNamespace, "delete", "secret", "demo-db-credentials")
		Expect(err).NotTo(HaveOccurred())

		Eventually(func() string { return readyReason("demo-db") }).Should(Equal("False/MissingCredentials"))
		Expect(get("villagedb/demo-db", "{.status.phase}")).To(Equal("Failed"))
		Consistently(func() bool { return exists("secret/demo-db-credentials") }, "10s", "2s").Should(BeFalse())

		Expect(kubectlApply(fmt.Sprintf(`apiVersion: v1
kind: Secret
metadata:
  name: demo-db-credentials
  namespace: %s
data:
  MYSQL_ROOT_PASSWORD: %s
`, testNamespace, password))).To(Succeed())
		Eventually(func() string { return readyReason("demo-db") }).Should(Equal("True/DatabaseReady"))
		Expect(get("secret/demo-db-credentials", "{.metadata.ownerReferences[0].name}")).To(Equal("demo-db"))
	})

	It("keeps managing resources after the operator restarts", func() {
		statefulSetVersion := get("statefulset/demo-db", "{.metadata.resourceVersion}")
		_, err := kubectl("-n", managerNamespace, "rollout", "restart", "deployment/villagesql-operator-controller-manager")
		Expect(err).NotTo(HaveOccurred())
		_, err = kubectl("-n", managerNamespace, "rollout", "status", "deployment/villagesql-operator-controller-manager", "--timeout=3m")
		Expect(err).NotTo(HaveOccurred())

		Expect(readyReason("demo-db")).To(Equal("True/DatabaseReady"))
		Expect(get("statefulset/demo-db", "{.metadata.resourceVersion}")).To(Equal(statefulSetVersion))

		_, err = kubectl("-n", testNamespace, "delete", "service", "demo-db")
		Expect(err).NotTo(HaveOccurred())
		Eventually(func() bool { return exists("service/demo-db") }).Should(BeTrue())
	})

	It("isolates multiple VillageDB instances", func() {
		Expect(kubectlApply(villageDBManifest("orders-db", "2Gi"))).To(Succeed())
		Eventually(func() string { return readyReason("orders-db") }).Should(Equal("True/DatabaseReady"))

		Expect(get("secret/orders-db-credentials", "{.data.MYSQL_ROOT_PASSWORD}")).NotTo(
			Equal(get("secret/demo-db-credentials", "{.data.MYSQL_ROOT_PASSWORD}")))
		Expect(get("pvc/orders-db-data", "{.spec.resources.requests.storage}")).To(Equal("2Gi"))
		Expect(get("pod/orders-db-0", "{.spec.volumes[0].persistentVolumeClaim.claimName}")).To(Equal("orders-db-data"))

		output, err := runSQL("orders-db", "SHOW DATABASES LIKE 'app'")
		Expect(err).NotTo(HaveOccurred(), output)
		Expect(output).To(BeEmpty(), "orders-db must not see demo-db data")
	})

	It("deletes all owned resources, including the PVC, when a VillageDB is deleted", func() {
		volumeName := get("pvc/demo-db-data", "{.spec.volumeName}")
		Expect(volumeName).NotTo(BeEmpty())
		_, err := kubectl("-n", testNamespace, "delete", "villagedb", "demo-db", "orders-db")
		Expect(err).NotTo(HaveOccurred())

		for _, resource := range []string{
			"statefulset/demo-db", "service/demo-db", "secret/demo-db-credentials", "pvc/demo-db-data",
			"statefulset/orders-db", "service/orders-db", "secret/orders-db-credentials", "pvc/orders-db-data",
		} {
			Eventually(func() bool { return exists(resource) }).Should(BeFalse(), "%s should be garbage collected", resource)
		}
		Eventually(func() error {
			_, err := kubectl("get", "pv", volumeName)
			return err
		}).Should(HaveOccurred(), "PV %s should be removed by its Delete reclaim policy", volumeName)
	})
})
