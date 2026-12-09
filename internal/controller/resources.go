package controller

import (
	"crypto/rand"
	"fmt"
	"math/big"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	databasev1alpha1 "github.com/kash2104/villagedb-operator/api/v1alpha1"
)

const (
	databasePort            = 3306
	databasePortName        = "mysql"
	dataDirectory           = "/var/lib/mysql"
	dataVolumeName          = "data"
	containerName           = "villagesql"
	rootPasswordKey         = "MYSQL_ROOT_PASSWORD"
	credentialsSecretSuffix = "-credentials"
	passwordLength          = 32
	passwordAlphabet        = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	managedByLabelValue     = "villagesql-operator"
	nameLabel               = "app.kubernetes.io/name"
	instanceLabel           = "app.kubernetes.io/instance"
	componentLabel          = "app.kubernetes.io/component"
	managedByLabel          = "app.kubernetes.io/managed-by"
	applicationLabelValue   = "villagesql"
)

var (
	readinessCommand = []string{"sh", "-c", `MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mysql --protocol=TCP -h127.0.0.1 -uroot -e "SELECT 1"`}
	livenessCommand  = []string{"mysqladmin", "--protocol=TCP", "-h127.0.0.1", "ping"}
)

func statefulSetName(villageDB *databasev1alpha1.VillageDB) string {
	return villageDB.Name
}

func serviceName(villageDB *databasev1alpha1.VillageDB) string {
	return villageDB.Name
}

func dataClaimName(villageDB *databasev1alpha1.VillageDB) string {
	return villageDB.Name + "-data"
}

func credentialsSecretName(villageDB *databasev1alpha1.VillageDB) string {
	return villageDB.Name + credentialsSecretSuffix
}

func databaseImage(villageDB *databasev1alpha1.VillageDB) string {
	return databasev1alpha1.ImageRepository + ":" + villageDB.Spec.Version
}

func databaseEndpoint(villageDB *databasev1alpha1.VillageDB) string {
	return fmt.Sprintf("%s.%s.svc.cluster.local:%d", serviceName(villageDB), villageDB.Namespace, databasePort)
}

func databasePodName(villageDB *databasev1alpha1.VillageDB) string {
	return statefulSetName(villageDB) + "-0"
}

func selectorLabels(villageDB *databasev1alpha1.VillageDB) map[string]string {
	return map[string]string{
		nameLabel:     applicationLabelValue,
		instanceLabel: villageDB.Name,
	}
}

func commonLabels(villageDB *databasev1alpha1.VillageDB) map[string]string {
	labels := selectorLabels(villageDB)
	labels[componentLabel] = "database"
	labels[managedByLabel] = managedByLabelValue
	return labels
}

func generatePassword() (string, error) {
	alphabetSize := big.NewInt(int64(len(passwordAlphabet)))
	password := make([]byte, passwordLength)
	for i := range password {
		index, err := rand.Int(rand.Reader, alphabetSize)
		if err != nil {
			return "", fmt.Errorf("generating random password: %w", err)
		}
		password[i] = passwordAlphabet[index.Int64()]
	}
	return string(password), nil
}

func buildCredentialsSecret(villageDB *databasev1alpha1.VillageDB, rootPassword string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      credentialsSecretName(villageDB),
			Namespace: villageDB.Namespace,
			Labels:    commonLabels(villageDB),
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{rootPasswordKey: []byte(rootPassword)},
	}
}

func buildDataClaim(villageDB *databasev1alpha1.VillageDB) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dataClaimName(villageDB),
			Namespace: villageDB.Namespace,
			Labels:    commonLabels(villageDB),
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: villageDB.Spec.Storage.Size},
			},
		},
	}
}

func buildService(villageDB *databasev1alpha1.VillageDB) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      serviceName(villageDB),
			Namespace: villageDB.Namespace,
			Labels:    commonLabels(villageDB),
		},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: selectorLabels(villageDB),
			Ports: []corev1.ServicePort{{
				Name:       databasePortName,
				Port:       databasePort,
				TargetPort: intstr.FromString(databasePortName),
				Protocol:   corev1.ProtocolTCP,
			}},
		},
	}
}

func buildStatefulSet(villageDB *databasev1alpha1.VillageDB) *appsv1.StatefulSet {
	return &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      statefulSetName(villageDB),
			Namespace: villageDB.Namespace,
			Labels:    commonLabels(villageDB),
		},
		Spec: appsv1.StatefulSetSpec{
			Replicas:    ptr.To[int32](1),
			ServiceName: serviceName(villageDB),
			Selector:    &metav1.LabelSelector{MatchLabels: selectorLabels(villageDB)},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: commonLabels(villageDB)},
				Spec:       buildPodSpec(villageDB),
			},
		},
	}
}

func buildPodSpec(villageDB *databasev1alpha1.VillageDB) corev1.PodSpec {
	return corev1.PodSpec{
		TerminationGracePeriodSeconds: ptr.To[int64](60),
		Containers: []corev1.Container{{
			Name:  containerName,
			Image: databaseImage(villageDB),
			Ports: []corev1.ContainerPort{{
				Name:          databasePortName,
				ContainerPort: databasePort,
				Protocol:      corev1.ProtocolTCP,
			}},
			Env: []corev1.EnvVar{{
				Name: rootPasswordKey,
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: credentialsSecretName(villageDB)},
						Key:                  rootPasswordKey,
					},
				},
			}},
			VolumeMounts: []corev1.VolumeMount{{Name: dataVolumeName, MountPath: dataDirectory}},
			StartupProbe: &corev1.Probe{
				ProbeHandler:     corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: livenessCommand}},
				PeriodSeconds:    5,
				TimeoutSeconds:   5,
				SuccessThreshold: 1,
				FailureThreshold: 60,
			},
			LivenessProbe: &corev1.Probe{
				ProbeHandler:     corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: livenessCommand}},
				PeriodSeconds:    10,
				TimeoutSeconds:   5,
				SuccessThreshold: 1,
				FailureThreshold: 6,
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:     corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: readinessCommand}},
				PeriodSeconds:    5,
				TimeoutSeconds:   5,
				SuccessThreshold: 1,
				FailureThreshold: 3,
			},
		}},
		Volumes: []corev1.Volume{{
			Name: dataVolumeName,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: dataClaimName(villageDB)},
			},
		}},
	}
}

func applyLabels(existing map[string]string, desired map[string]string) map[string]string {
	if existing == nil {
		existing = map[string]string{}
	}
	for key, value := range desired {
		existing[key] = value
	}
	return existing
}

func applyServiceSpec(existing *corev1.Service, desired *corev1.Service) {
	existing.Labels = applyLabels(existing.Labels, desired.Labels)
	existing.Spec.Type = desired.Spec.Type
	existing.Spec.Selector = desired.Spec.Selector
	existing.Spec.Ports = desired.Spec.Ports
}

func applyStatefulSetSpec(existing *appsv1.StatefulSet, desired *appsv1.StatefulSet) {
	existing.Labels = applyLabels(existing.Labels, desired.Labels)
	existing.Spec.Replicas = desired.Spec.Replicas

	template := &existing.Spec.Template
	desiredPod := desired.Spec.Template.Spec
	template.Labels = applyLabels(template.Labels, desired.Spec.Template.Labels)
	template.Spec.TerminationGracePeriodSeconds = desiredPod.TerminationGracePeriodSeconds
	template.Spec.Volumes = desiredPod.Volumes

	if len(template.Spec.Containers) != 1 || template.Spec.Containers[0].Name != containerName {
		template.Spec.Containers = desiredPod.Containers
		return
	}
	container := &template.Spec.Containers[0]
	desiredContainer := desiredPod.Containers[0]
	container.Image = desiredContainer.Image
	container.Ports = desiredContainer.Ports
	container.Env = desiredContainer.Env
	container.VolumeMounts = desiredContainer.VolumeMounts
	container.StartupProbe = desiredContainer.StartupProbe
	container.LivenessProbe = desiredContainer.LivenessProbe
	container.ReadinessProbe = desiredContainer.ReadinessProbe
}
