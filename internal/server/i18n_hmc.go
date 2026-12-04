package server

// Strings of the Host Management (HMC API) feature: the build option (stage
// 2), the deploy-time host settings (stage 3) and the node cards (stages 4
// and 5) add their keys here.
func init() {
	addReskinKeys("en", hmcEN)
	addReskinKeys("fr", hmcFR)
}

var hmcEN = map[string]string{
	"hmc.build.title":     "Host management after deployment (experimental)",
	"hmc.build.manage":    "Let autodeploy-web manage these appliances",
	"hmc.build.help":      "Adds a Host Administrator named autodeploy-api with a Host Management API key. autodeploy-web uses the key to apply host settings during deployment and to show the appliance's status and actions on the deployment page. A new key and password are drawn at every build; templates never store them. Requires Veeam 13.2 or later.",
	"hmc.build.power":     "Allow reboot and shutdown from autodeploy-web",
	"hmc.build.days":      "Key validity (days)",
	"hmc.build.days_hint": "1 to 365. After expiry, paste a new key created in the appliance's Host Management UI.",
	"hmc.build.reserved":  "The name autodeploy-api is reserved for the automation user.",
	"wiz.adv.hmc.label":   "Host management",
	"wiz.adv.hmc.desc":    "API key so autodeploy-web can tune and monitor the appliance",
}

var hmcFR = map[string]string{
	"hmc.build.title":     "Gestion de l'hôte après déploiement (expérimental)",
	"hmc.build.manage":    "Laisser autodeploy-web gérer ces appliances",
	"hmc.build.help":      "Ajoute un Host Administrator nommé autodeploy-api avec une clé de l'API Host Management. autodeploy-web s'en sert pour appliquer des réglages d'hôte au déploiement et pour afficher l'état et les actions de l'appliance sur la page du déploiement. Une nouvelle clé et un nouveau mot de passe sont tirés à chaque build ; les modèles ne les enregistrent jamais. Nécessite Veeam 13.2 ou plus récent.",
	"hmc.build.power":     "Autoriser le redémarrage et l'arrêt depuis autodeploy-web",
	"hmc.build.days":      "Validité de la clé (jours)",
	"hmc.build.days_hint": "De 1 à 365. Après expiration, collez une nouvelle clé créée dans l'interface Host Management de l'appliance.",
	"hmc.build.reserved":  "Le nom autodeploy-api est réservé à l'utilisateur d'automatisation.",
	"wiz.adv.hmc.label":   "Gestion de l'hôte",
	"wiz.adv.hmc.desc":    "Clé API pour qu'autodeploy-web règle et surveille l'appliance",
}
