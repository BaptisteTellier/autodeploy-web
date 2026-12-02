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

	// dashboard
	"dash.attention": "Running / needs attention",

	// step 2: journey links
	"wiz.save_template":      "Save as template",
	"wiz.save_template_hint": "Optional: keeps this setup in Library > Templates so you can build it again.",
	"wiz.build_error":        "Build refused: ",
	"wiz.name_required":      "Template name required (or untick \"Save as template\").",
	"wiz.name_invalid":       "Invalid template name (letters, digits, space, dash, dot, underscore; up to 64 characters).",
	"journey.configure":      "Configure",
	"journey.build":          "Build",
	"journey.deploy":         "Deploy",
	"journey.wire":           "Wire",
	"journey.deploy_this":    "Deploy this",
	"journey.next_title":     "Next step",
	"journey.next_build":     "The media is ready. Download it, or deploy it to a hypervisor.",
	"journey.next_ks":        "Kickstart file for this build",
	"journey.next_deploy":    "The appliance is installed.",
	"journey.open_appliance": "Open appliance",
	"journey.built_from":     "Built from",
	"journey.start_from":     "Start from",
	"journey.start_deps":     "Recent deployments",
	"journey.start_outputs":  "Recent built media",
	"journey.redeploy":       "Redeploy",
	"journey.output_unknown": "This build is unknown or not finished: nothing was prefilled.",
	"journey.output_prefill": "Prefilled from build",

	// step 3: method question
	"form.method_diff_title":     "What is different?",
	"form.method_diff_body":      "Veeam 13.2.0.193 and later read their answers from a small configuration disk attached next to the stock Veeam ISO. Older builds need a patched copy of the Veeam ISO for each node. The two methods also offer different settings:",
	"form.method_switch_confirm": "Switching version reloads the page with the defaults of the other method. These edited fields will be lost:",
	"common.ok":                  "OK",
	"common.cancel":              "Cancel",
	"common.confirm":             "Confirm",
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

	"dash.attention": "En cours / à surveiller",

	"wiz.save_template":      "Enregistrer comme modèle",
	"wiz.save_template_hint": "Facultatif : garde cette configuration dans Bibliothèque > Modèles pour la reconstruire plus tard.",
	"wiz.build_error":        "Construction refusée : ",
	"wiz.name_required":      "Nom du modèle requis (ou décochez « Enregistrer comme modèle »).",
	"wiz.name_invalid":       "Nom de modèle invalide (lettres, chiffres, espace, tiret, point, souligné ; 64 caractères au plus).",
	"journey.configure":      "Configurer",
	"journey.build":          "Construire",
	"journey.deploy":         "Déployer",
	"journey.wire":           "Câbler",
	"journey.deploy_this":    "Déployer ce média",
	"journey.next_title":     "Étape suivante",
	"journey.next_build":     "Le média est prêt. Téléchargez-le ou déployez-le sur un hyperviseur.",
	"journey.next_ks":        "Fichier kickstart de cette construction",
	"journey.next_deploy":    "L'appliance est installée.",
	"journey.open_appliance": "Ouvrir l'appliance",
	"journey.built_from":     "Construit par",
	"journey.start_from":     "Partir de",
	"journey.start_deps":     "Déploiements récents",
	"journey.start_outputs":  "Médias construits récents",
	"journey.redeploy":       "Redéployer",
	"journey.output_unknown": "Cette construction est inconnue ou pas terminée : rien n'a été prérempli.",
	"journey.output_prefill": "Prérempli depuis la construction",

	"form.method_diff_title":     "Qu'est-ce qui change ?",
	"form.method_diff_body":      "Veeam 13.2.0.193 et plus récent lisent leurs réponses sur un petit disque de configuration attaché à côté de l'ISO Veeam d'origine. Les versions plus anciennes demandent une copie patchée de l'ISO Veeam pour chaque nœud. Les deux méthodes proposent aussi des réglages différents :",
	"form.method_switch_confirm": "Changer de version recharge la page avec les valeurs par défaut de l'autre méthode. Ces champs modifiés seront perdus :",
	"common.ok":                  "OK",
	"common.cancel":              "Annuler",
	"common.confirm":             "Confirmer",
}
