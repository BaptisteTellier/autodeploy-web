package server

import "testing"

// identicalOK lists the keys whose English and French texts are meant to be
// the same: product and feature names, units, codes and punctuation.
var identicalOK = map[string]bool{
	"hmc.card.services": true, "hmc.card.volumes": true, "hmc.card.appliance": true, "hmc.card.bundles": true,
	"admin.eyebrow": true, "conn.kind_veeam": true, "conn.th_type": true, "common.actions": true, "common.ok": true, "craft.tab_curl": true,
	"craft.tab_ps": true, "craft.title": true, "deploy.destination": true, "deploy.group_proxy": true,
	"deploy.group_vsa": true, "deploy.kind_vsa+proxy": true, "deploy.node_ip": true, "deploy.nx_port": true,
	"deploy.provider_workstation": true, "deploy.swagger_open": true, "deploy.vs_datacenter": true,
	"deploy.wire_s3_bucket": true, "deploy.wire_s3_mount_none": true, "deploy.wire_syslog_port": true,
	"form.admin_legend": true, "form.appliance": true, "form.debug": true, "form.ntp": true,
	"form.seed_card_options": true, "form.so_legend": true, "form.summary_auto": true, "job.source": true,
	"js.delete_q_post": true, "lic.none_post": true, "out.none_post": true, "review.media_ks": true,
	"review.totals": true, "shell.nav.github": true, "stage.licence": true, "stage.node_exporter": true,
	"stage.syslog": true, "th.actions": true, "th.appliance": true, "th.date": true, "th.id": true,
	"tpl.th_type": true, "wiz.adv.lic.label": true, "wiz.adv.mon.label": true, "wiz.step.5.title": true,
	"wiz.step.6.title": true, "wiz.steplabel.1": true, "wiz.steplabel.seed.1": true,
	"wiz.steplabel.seed.5": true, "ws.dl": true,
}

// TestI18nParity: every English key has a French text and the reverse, and a
// French text equal to the English one is listed in identicalOK (otherwise it
// is most likely an untranslated string).
func TestI18nParity(t *testing.T) {
	en, fr := translations["en"], translations["fr"]
	for k, v := range en {
		fv, ok := fr[k]
		switch {
		case !ok:
			t.Errorf("key %s has no French text", k)
		case fv == v && !identicalOK[k]:
			t.Errorf("key %s is not translated (%q); translate it or add it to identicalOK", k, v)
		}
	}
	for k := range fr {
		if _, ok := en[k]; !ok {
			t.Errorf("key %s has no English text", k)
		}
	}
	for k := range identicalOK {
		if en[k] != fr[k] {
			t.Errorf("identicalOK lists %s but its texts differ: drop it from the list", k)
		}
	}
}
