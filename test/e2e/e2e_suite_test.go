//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kash2104/villagedb-operator/test/utils"
)

const (
	managerImage     = "villagesql-operator:0.1.0"
	databaseImage    = "villagesql/server:mysql-9.7_0.0.8"
	managerNamespace = "villagesql-operator-system"
	testNamespace    = "villagedb-e2e"
)

func TestE2E(t *testing.T) {
	RegisterFailHandler(Fail)
	SetDefaultEventuallyTimeout(5 * time.Minute)
	SetDefaultEventuallyPollingInterval(2 * time.Second)
	_, _ = fmt.Fprintf(GinkgoWriter, "Starting villagesql-operator e2e test suite\n")
	RunSpecs(t, "e2e suite")
}

var _ = BeforeSuite(func() {
	Expect(os.Setenv("KUBECTL_KUBERC", "false")).To(Succeed())

	By("building the manager image")
	_, err := utils.Run(exec.Command("make", "docker-build", "IMG="+managerImage))
	Expect(err).NotTo(HaveOccurred())

	By("loading the manager and VillageSQL images into kind")
	Expect(utils.LoadImageToKindClusterWithName(managerImage)).To(Succeed())
	if _, err := utils.Run(exec.Command("docker", "image", "inspect", databaseImage)); err != nil {
		_, err = utils.Run(exec.Command("docker", "pull", databaseImage))
		Expect(err).NotTo(HaveOccurred())
	}
	Expect(utils.LoadImageToKindClusterWithName(databaseImage)).To(Succeed())

	By("installing the CRD and deploying the operator")
	_, err = utils.Run(exec.Command("make", "install"))
	Expect(err).NotTo(HaveOccurred())
	_, err = utils.Run(exec.Command("make", "deploy", "IMG="+managerImage))
	Expect(err).NotTo(HaveOccurred())
	_, err = kubectl("-n", managerNamespace, "rollout", "status", "deployment/villagesql-operator-controller-manager", "--timeout=3m")
	Expect(err).NotTo(HaveOccurred())

	_, err = kubectl("create", "namespace", testNamespace)
	Expect(err).NotTo(HaveOccurred())
})

var _ = AfterSuite(func() {
	By("removing the test namespace, operator and CRD")
	_, _ = kubectl("delete", "namespace", testNamespace, "--ignore-not-found", "--timeout=3m")
	_, _ = utils.Run(exec.Command("make", "undeploy", "ignore-not-found=true"))
	_, _ = utils.Run(exec.Command("make", "uninstall", "ignore-not-found=true"))
})
