package controller

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	databasev1alpha1 "github.com/kash2104/villagedb-operator/api/v1alpha1"
)

const (
	sampleName      = "demo-db"
	sampleNamespace = "apps"
)

func sampleVillageDB() *databasev1alpha1.VillageDB {
	return &databasev1alpha1.VillageDB{
		ObjectMeta: metav1.ObjectMeta{Name: sampleName, Namespace: sampleNamespace},
		Spec: databasev1alpha1.VillageDBSpec{
			Version: testVersion,
			Storage: databasev1alpha1.StorageSpec{Size: resource.MustParse("5Gi")},
		},
	}
}

func TestResourceNames(t *testing.T) {
	villageDB := sampleVillageDB()
	cases := map[string]string{
		buildStatefulSet(villageDB).Name:           "demo-db",
		buildService(villageDB).Name:               "demo-db",
		buildDataClaim(villageDB).Name:             "demo-db-data",
		buildCredentialsSecret(villageDB, "").Name: "demo-db-credentials",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("resource name = %q, want %q", got, want)
		}
	}
	if got, want := databaseEndpoint(villageDB), "demo-db.apps.svc.cluster.local:3306"; got != want {
		t.Errorf("endpoint = %q, want %q", got, want)
	}
}

func TestGeneratePassword(t *testing.T) {
	first, err := generatePassword()
	if err != nil {
		t.Fatal(err)
	}
	second, err := generatePassword()
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != passwordLength {
		t.Errorf("password length = %d, want %d", len(first), passwordLength)
	}
	if first == second {
		t.Error("two generated passwords are identical")
	}
	for _, character := range first {
		if !strings.ContainsRune(passwordAlphabet, character) {
			t.Errorf("password contains character %q outside the alphabet", character)
		}
	}
}

func TestBuildCredentialsSecret(t *testing.T) {
	secret := buildCredentialsSecret(sampleVillageDB(), "s3cret")
	if secret.Namespace != sampleNamespace {
		t.Errorf("namespace = %q, want apps", secret.Namespace)
	}
	if got := string(secret.Data[rootPasswordKey]); got != "s3cret" {
		t.Errorf("%s = %q, want s3cret", rootPasswordKey, got)
	}
}

func TestBuildDataClaim(t *testing.T) {
	claim := buildDataClaim(sampleVillageDB())
	requested := claim.Spec.Resources.Requests[corev1.ResourceStorage]
	if requested.Cmp(resource.MustParse("5Gi")) != 0 {
		t.Errorf("requested storage = %s, want 5Gi", requested.String())
	}
	if len(claim.Spec.AccessModes) != 1 || claim.Spec.AccessModes[0] != corev1.ReadWriteOnce {
		t.Errorf("access modes = %v, want [ReadWriteOnce]", claim.Spec.AccessModes)
	}
}

func TestBuildStatefulSet(t *testing.T) {
	villageDB := sampleVillageDB()
	statefulSet := buildStatefulSet(villageDB)

	if statefulSet.Spec.Replicas == nil || *statefulSet.Spec.Replicas != 1 {
		t.Fatalf("replicas = %v, want 1", statefulSet.Spec.Replicas)
	}
	selector, err := metav1.LabelSelectorAsSelector(statefulSet.Spec.Selector)
	if err != nil {
		t.Fatal(err)
	}
	if !selector.Matches(labels.Set(statefulSet.Spec.Template.Labels)) {
		t.Error("statefulset selector does not match its pod template labels")
	}

	podSpec := statefulSet.Spec.Template.Spec
	if len(podSpec.Containers) != 1 {
		t.Fatalf("containers = %d, want 1", len(podSpec.Containers))
	}
	container := podSpec.Containers[0]
	if container.Image != "villagesql/server:mysql-9.7_0.0.8" {
		t.Errorf("image = %q", container.Image)
	}
	if len(container.Ports) != 1 || container.Ports[0].ContainerPort != 3306 {
		t.Errorf("ports = %v, want 3306", container.Ports)
	}
	if len(container.VolumeMounts) != 1 || container.VolumeMounts[0].MountPath != "/var/lib/mysql" {
		t.Errorf("volume mounts = %v, want /var/lib/mysql", container.VolumeMounts)
	}
	if len(podSpec.Volumes) != 1 || podSpec.Volumes[0].PersistentVolumeClaim == nil ||
		podSpec.Volumes[0].PersistentVolumeClaim.ClaimName != "demo-db-data" {
		t.Errorf("volumes = %v, want claim demo-db-data", podSpec.Volumes)
	}

	if len(container.Env) != 1 || container.Env[0].Name != rootPasswordKey || container.Env[0].Value != "" ||
		container.Env[0].ValueFrom == nil || container.Env[0].ValueFrom.SecretKeyRef == nil ||
		container.Env[0].ValueFrom.SecretKeyRef.Name != "demo-db-credentials" ||
		container.Env[0].ValueFrom.SecretKeyRef.Key != rootPasswordKey {
		t.Errorf("env = %v, want %s from secret demo-db-credentials", container.Env, rootPasswordKey)
	}

	for name, probe := range map[string]*corev1.Probe{
		"startup": container.StartupProbe, "liveness": container.LivenessProbe, "readiness": container.ReadinessProbe,
	} {
		if probe == nil || probe.Exec == nil {
			t.Errorf("%s probe must be an exec probe", name)
		}
	}
	readiness := strings.Join(container.ReadinessProbe.Exec.Command, " ")
	if !strings.Contains(readiness, "SELECT 1") || !strings.Contains(readiness, "MYSQL_PWD") {
		t.Errorf("readiness probe must authenticate and run a query, got %q", readiness)
	}
}

func TestBuildService(t *testing.T) {
	villageDB := sampleVillageDB()
	service := buildService(villageDB)
	if service.Spec.Type != corev1.ServiceTypeClusterIP {
		t.Errorf("type = %s, want ClusterIP", service.Spec.Type)
	}
	if len(service.Spec.Ports) != 1 || service.Spec.Ports[0].Port != 3306 {
		t.Errorf("ports = %v, want 3306", service.Spec.Ports)
	}
	podLabels := labels.Set(buildStatefulSet(villageDB).Spec.Template.Labels)
	if !labels.SelectorFromSet(service.Spec.Selector).Matches(podLabels) {
		t.Error("service selector does not match the database pod labels")
	}
	other := sampleVillageDB()
	other.Name = "other-db"
	if labels.SelectorFromSet(service.Spec.Selector).Matches(labels.Set(buildStatefulSet(other).Spec.Template.Labels)) {
		t.Error("service selector must not match pods of another VillageDB")
	}
}
