package server

// Texts added by the "linked pages" design (docs/designs/ui-ux-journey.md).
// addReskinKeys only adds keys that do not exist yet, so renamed labels are
// edited in place in i18n.go / i18n_reskin.go; this file holds new keys only.
func init() {
	addReskinKeys("en", journeyEN)
	addReskinKeys("fr", journeyFR)
}

var journeyEN = map[string]string{
	// navigation
	"shell.group.create":      "Create",
	"shell.group.inventory":   "Inventory",
	"shell.nav.build_media":   "Build media",
	"shell.nav.deployments":   "Deployments",
	"shell.nav.builds":        "Builds",
	"shell.nav.media":         "Media",
	"shell.nav.templates":     "Templates",
	"shell.crumb.deployments": "Inventory",
	"shell.title.deployments": "Deployments",
	"shell.crumb.builds":      "Inventory",
	"shell.title.builds":      "Builds",
	"shell.crumb.templates":   "Library",
	"shell.title.templates":   "Templates",

	// media tabs
	"media.tab_source": "Source ISOs",
	"media.tab_built":  "Built media",

	// templates page
	"tpl.title":          "Saved templates",
	"tpl.intro":          "Every saved setup: build templates (wizard and expert form), deploy templates and wiring-script templates. Click a name to open it in its form.",
	"tpl.th_type":        "Type",
	"tpl.th_name":        "Name",
	"tpl.th_updated":     "Updated",
	"tpl.kind_build":     "Build",
	"tpl.kind_deploy":    "Deploy",
	"tpl.kind_wiring":    "Wiring script",
	"tpl.kind_example":   "Example",
	"tpl.open":           "Open in its form",
	"tpl.delete":         "Delete template",
	"tpl.delete_confirm": "Delete template",
	"tpl.delete_failed":  "Delete failed:",
	"tpl.none":           "No template saved yet. Use \"Save as template\" in the wizard, the expert form, the deploy page or the wiring-script page.",
}

var journeyFR = map[string]string{
	"shell.group.create":      "Créer",
	"shell.group.inventory":   "Inventaire",
	"shell.nav.build_media":   "Construire un média",
	"shell.nav.deployments":   "Déploiements",
	"shell.nav.builds":        "Constructions",
	"shell.nav.media":         "Médias",
	"shell.nav.templates":     "Modèles",
	"shell.crumb.deployments": "Inventaire",
	"shell.title.deployments": "Déploiements",
	"shell.crumb.builds":      "Inventaire",
	"shell.title.builds":      "Constructions",
	"shell.crumb.templates":   "Bibliothèque",
	"shell.title.templates":   "Modèles",

	"media.tab_source": "ISO sources",
	"media.tab_built":  "Médias construits",

	"tpl.title":          "Modèles enregistrés",
	"tpl.intro":          "Toutes les configurations enregistrées : modèles de construction (assistant et formulaire expert), modèles de déploiement et modèles de script de câblage. Cliquez sur un nom pour l'ouvrir dans son formulaire.",
	"tpl.th_type":        "Type",
	"tpl.th_name":        "Nom",
	"tpl.th_updated":     "Modifié",
	"tpl.kind_build":     "Construction",
	"tpl.kind_deploy":    "Déploiement",
	"tpl.kind_wiring":    "Script de câblage",
	"tpl.kind_example":   "Exemple",
	"tpl.open":           "Ouvrir dans son formulaire",
	"tpl.delete":         "Supprimer le modèle",
	"tpl.delete_confirm": "Supprimer le modèle",
	"tpl.delete_failed":  "Échec de la suppression :",
	"tpl.none":           "Aucun modèle enregistré. Utilisez « Enregistrer comme modèle » dans l'assistant, le formulaire expert, la page de déploiement ou la page du script de câblage.",
}
