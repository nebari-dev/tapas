//go:build !local

package servercmd

import (
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/jobs/notify"
	"github.com/nebari-dev/javo/internal/store"
)

// addNotifications registers with mgr the runnable that sends failure notices
// to the ConfigMap's own subscriptions and mails what waits for people
// (internal/deliver), a job's owner included, to their verified address when
// the ConfigMap has an email service.
func addNotifications(mgr ctrl.Manager, db *store.Store, f notificationFlags, platform config.Platform, publicURL string) error {
	kube, err := kubernetes.NewForConfig(mgr.GetConfig())
	if err != nil {
		return err
	}
	n, err := notify.New(notify.Config{
		Store: db, Kube: kube, Namespace: f.namespace,
		ConfigMapName: f.configMap, SecretName: f.secret,
		PublicURL: publicURL, Product: platform.Branding.ShortName(), SignInAge: platform.API.Tokens.GroupsMaxAge.Duration,
	})
	if err != nil {
		return err
	}
	return mgr.Add(n)
}
