package server

// Texts of seed deploy (stage S3): the deploy form, the readiness messages and
// the leftover-seed banner of the deployment page. Same mechanism as
// i18n_seed.go: a key is only added when it does not exist yet.
func init() {
	addReskinKeys("en", seedDeployEN)
	addReskinKeys("fr", seedDeployFR)
}

var seedDeployEN = map[string]string{
	// deploy form
	"deploy.seed_tag":              "configuration disk",
	"deploy.seed_note":             "Configuration disk: the stock Veeam ISO is the installer and this disk configures the appliance. The VM always powers on, and the disk is removed from the hypervisor after the install.",
	"deploy.power_on_seed":         "Configuration disks need the VMs to be powered on: the disk is removed after the install.",
	"deploy.boot_mode_seed":        "Configuration disk",
	"deploy.warn_seed_mixed":       "A deployment uses either configuration disks or patched ISOs, not both.",
	"deploy.warn_seed_unsupported": "This hypervisor cannot deploy configuration disks yet. Pick a patched ISO, or use Proxmox.",
	"deploy.warn_seed_ks":          "Remote kickstart cannot be combined with configuration disks.",
	"deploy.warn_seed_old_iso":     "The ISO file name shows a build older than 13.2.0.193. Configuration disks need Veeam 13.2.0.193 or later; the install may not apply the configuration.",
	"deploy.seed_base_iso_hint":    "The original Veeam ISO that installs the appliance. It is not modified.",
	"deploy.iso_group_hv":          "On the hypervisor",
	"deploy.iso_group_local":       "In the autodeploy-web media (copied to the hypervisor if missing)",
	"deploy.iso_group_other":       "Not found",
	"deploy.iso_load":              "List the hypervisor's ISOs",
	"deploy.iso_loaded":            "{n} ISO(s) found on the hypervisor.",
	"deploy.iso_hint":              "An ISO already on the hypervisor is used as is, so it does not need to be in the media. Connect & load lists them.",

	// server-side refusals
	"deploy.err_seed_mixed":       "A deployment uses either configuration disks or patched ISOs, not both.",
	"deploy.err_seed_ks":          "Remote kickstart cannot be combined with configuration disks.",
	"deploy.err_seed_unsupported": "This hypervisor cannot deploy configuration disks yet. Pick a patched ISO, or use Proxmox.",
	"deploy.err_wire_temp_pw":     "Wiring needs to log in to the VSA, which a temporary admin password refuses. Untick wiring, or build the configuration disk without a temporary admin password.",

	// deployment page
	"deploy.seed_left_title":       "Configuration disk still on hypervisor storage",
	"deploy.seed_left_body":        "The configuration disk holds clear-text secrets and could not be removed by the app. Delete it on the hypervisor storage yourself:",
	"deploy.seed_left_cleared":     "I deleted it",
	"deploy.seed_remove_manual":    "The app cannot reach the hypervisor for this deployment: delete the VM yourself before deploying this media again.",
	"deploy.remove_no_hv":          "This deployment was reloaded after a restart: the app no longer has the hypervisor connection, so its VMs will NOT be destroyed. The record keeps each VM id so you can delete them on the hypervisor.",
	"deploy.redeploy":              "Redeploy",
	"deploy.remove_confirm_no_hv":  "I understand the VMs stay on the hypervisor and I must delete them myself.",
	"deploy.remove_button_no_hv":   "Mark as removed",
	"deploy.redeploy_hint":         "Reloaded after a restart: opens the deploy form prefilled with this deployment. Re-enter the passwords, then launch.",
	"deploy.seed_remove_wait_note": "Removing a configuration-disk deployment first detaches and deletes the configuration disk, which can take a few minutes.",
}

var seedDeployFR = map[string]string{
	"deploy.seed_tag":              "disque de configuration",
	"deploy.seed_note":             "Disque de configuration : l'ISO Veeam d'origine installe et ce disque configure l'appliance. La VM est toujours démarrée, et le disque est retiré de l'hyperviseur après l'installation.",
	"deploy.power_on_seed":         "Les disques de configuration nécessitent que les VMs soient démarrées : le disque est retiré après l'installation.",
	"deploy.boot_mode_seed":        "Disque de configuration",
	"deploy.warn_seed_mixed":       "Un déploiement utilise soit des disques de configuration, soit des ISO patchées, pas les deux.",
	"deploy.warn_seed_unsupported": "Cet hyperviseur ne sait pas encore déployer des disques de configuration. Choisissez une ISO patchée, ou utilisez Proxmox.",
	"deploy.warn_seed_ks":          "Le kickstart distant ne peut pas être combiné avec des disques de configuration.",
	"deploy.warn_seed_old_iso":     "Le nom du fichier ISO indique un build antérieur à 13.2.0.193. Les disques de configuration demandent Veeam 13.2.0.193 ou plus récent ; l'installation risque de ne pas appliquer la configuration.",
	"deploy.seed_base_iso_hint":    "L'ISO Veeam d'origine qui installe l'appliance. Il n'est pas modifié.",
	"deploy.iso_group_hv":          "Sur l'hyperviseur",
	"deploy.iso_group_local":       "Dans les médias autodeploy-web (copiée sur l'hyperviseur si absente)",
	"deploy.iso_group_other":       "Introuvable",
	"deploy.iso_load":              "Lister les ISO de l'hyperviseur",
	"deploy.iso_loaded":            "{n} ISO trouvée(s) sur l'hyperviseur.",
	"deploy.iso_hint":              "Une ISO déjà présente sur l'hyperviseur est utilisée telle quelle : inutile de l'avoir dans les médias. Connecter & charger les liste.",

	"deploy.err_seed_mixed":       "Un déploiement utilise soit des disques de configuration, soit des ISO patchées, pas les deux.",
	"deploy.err_seed_ks":          "Le kickstart distant ne peut pas être combiné avec des disques de configuration.",
	"deploy.err_seed_unsupported": "Cet hyperviseur ne sait pas encore déployer des disques de configuration. Choisissez une ISO patchée, ou utilisez Proxmox.",
	"deploy.err_wire_temp_pw":     "Le câblage doit se connecter au VSA, ce qu'un mot de passe admin temporaire refuse. Décochez le câblage, ou construisez le disque de configuration sans mot de passe admin temporaire.",

	"deploy.seed_left_title":       "Disque de configuration encore sur le stockage de l'hyperviseur",
	"deploy.seed_left_body":        "Le disque de configuration contient des secrets en clair et l'application n'a pas pu le retirer. Supprimez-le vous-même sur le stockage de l'hyperviseur :",
	"deploy.seed_left_cleared":     "Je l'ai supprimé",
	"deploy.seed_remove_manual":    "L'application ne peut pas joindre l'hyperviseur pour ce déploiement : supprimez la VM vous-même avant de redéployer cette sortie.",
	"deploy.remove_no_hv":          "Ce déploiement a été rechargé après un redémarrage : l'application n'a plus la connexion à l'hyperviseur, ses VMs ne seront donc PAS détruites. L'enregistrement garde l'id de chaque VM pour que vous puissiez les supprimer sur l'hyperviseur.",
	"deploy.redeploy":              "Redéployer",
	"deploy.remove_confirm_no_hv":  "Je comprends que les VMs restent sur l'hyperviseur et que je dois les supprimer moi-même.",
	"deploy.remove_button_no_hv":   "Marquer comme supprimé",
	"deploy.redeploy_hint":         "Rechargé après un redémarrage : ouvre le formulaire de déploiement pré-rempli avec ce déploiement. Ressaisissez les mots de passe, puis lancez.",
	"deploy.seed_remove_wait_note": "Supprimer un déploiement par disque de configuration détache et supprime d'abord le disque de configuration, ce qui peut prendre quelques minutes.",
}
