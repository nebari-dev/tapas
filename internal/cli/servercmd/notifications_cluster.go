//go:build !local

package servercmd

import (
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/jobs/notify"
	"github.com/nebari-dev/javo/internal/store"
)

// addNotifications registers the failure-notice runnable with mgr. Failure
// notices go to the ConfigMap's own subscriptions only, not to the owner's
// address; the notices that wait for people (internal/deliver) are mailed to
// their verified address when the ConfigMap has an email service.
func addNotifications(mgr ctrl.Manager, db *store.Store, f notificationFlags, platform config.Platform, publicURL string) error {
	kube, err := kubernetes.NewForConfig(mgr.GetConfig())
	if err != nil {
		return err
	}
	n, err := notify.New(notify.Config{
		Store: db, Kube: kube, Namespace: f.namespace,
		ConfigMapName: f.configMap, SecretName: f.secret, Recipients: notify.NoRecipients{},
		PublicURL: publicURL, Product: platform.Branding.ShortName(), SignInAge: platform.API.Tokens.GroupsMaxAge.Duration,
	})
	if err != nil {
		return err
	}
	return mgr.Add(n)
}
