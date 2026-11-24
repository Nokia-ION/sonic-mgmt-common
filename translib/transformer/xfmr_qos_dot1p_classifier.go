package transformer

////////////////////////////////////////////////////////////////////////////////
//
// Classifiers matching on the 802.1p priority code point, through the
// sonic-qos-ext:pcp leaf under a term's l2 conditions.
//
// SONiC classifies on PCP with a DOT1P_TO_TC_MAP bound to the interface as
// PORT_QOS_MAP dot1p_to_tc_map, the way a DSCP classifier is a DSCP_TO_TC_MAP.
// A classifier whose terms match on pcp is held the same way:
//
//	DOT1P_TO_TC_MAP|<classifier>                 pcp -> traffic class
//	QOS_UMF_CLASSIFIER|<classifier>              type
//	QOS_UMF_CLASSIFIER_TERM|<classifier>|<term>  pcp
//
// The map keeps only value to traffic class pairs; the term records keep which
// term named which PCP, so a term reads back under its id.
//
////////////////////////////////////////////////////////////////////////////////

import (
	"fmt"
	"strconv"

	"github.com/Azure/sonic-mgmt-common/translib/db"
	lvl "github.com/Azure/sonic-mgmt-common/translib/log"
	"github.com/Azure/sonic-mgmt-common/translib/ocbinds"
	"github.com/Azure/sonic-mgmt-common/translib/tlerr"
	log "github.com/golang/glog"
	"github.com/openconfig/ygot/ygot"
)

const (
	qosDot1pMapTbl     = "DOT1P_TO_TC_MAP"
	qosDot1pIntfField  = "dot1p_to_tc_map"
	qosClsPathPrefix   = "/openconfig-qos:qos/classifiers/classifier"
	qosClsTermsPath    = qosClsPathPrefix + "/terms"
	qosClsTermPath     = qosClsTermsPath + "/term"
	qosUmfClassifierEt = "ethernet"
)

func qosTermPcp(term *ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Terms_Term) *uint8 {
	if term == nil || term.Conditions == nil || term.Conditions.L2 == nil || term.Conditions.L2.Config == nil {
		return nil
	}
	return term.Conditions.L2.Config.Pcp
}

// qosTermMatchesBeyondPcp reports whether a term asks for anything a
// DOT1P_TO_TC_MAP entry cannot hold: a match on another field, or a remark.
func qosTermMatchesBeyondPcp(term *ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Terms_Term) bool {
	if term == nil {
		return false
	}
	if qosTermUsesAcl(term) {
		return true
	}
	if c := term.Conditions; c != nil {
		if c.Ipv4 != nil && c.Ipv4.Config != nil && (c.Ipv4.Config.Dscp != nil || len(c.Ipv4.Config.DscpSet) > 0) {
			return true
		}
		if c.Ipv6 != nil && c.Ipv6.Config != nil && (c.Ipv6.Config.Dscp != nil || len(c.Ipv6.Config.DscpSet) > 0) {
			return true
		}
		if c.L2 != nil && c.L2.Config != nil {
			cfg := c.L2.Config
			if cfg.SourceMac != nil || cfg.SourceMacMask != nil ||
				cfg.DestinationMac != nil || cfg.DestinationMacMask != nil {
				return true
			}
		}
	}
	return false
}

// qosClassifierRequestIsDot1p reports whether the request makes a classifier
// one that matches on PCP: it is of type ETHERNET or a term matches on pcp.
func qosClassifierRequestIsDot1p(clsObj *ocbinds.OpenconfigQos_Qos_Classifiers_Classifier) bool {
	if clsObj == nil {
		return false
	}
	if clsObj.Config != nil && clsObj.Config.Type == ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Config_Type_ETHERNET {
		return true
	}
	if clsObj.Terms != nil {
		for _, term := range clsObj.Terms.Term {
			if qosTermPcp(term) != nil {
				return true
			}
		}
	}
	return false
}

// qosDscpMapHasValues reports whether a classifier's DSCP_TO_TC_MAP maps any
// value. A row without one is what a classifier written before its terms
// leaves, and says nothing about what the classifier matches on.
func qosDscpMapHasValues(d *db.DB, name string) bool {
	entry, err := d.GetEntry(&db.TableSpec{Name: "DSCP_TO_TC_MAP"}, db.Key{Comp: []string{name}})
	if err != nil {
		return false
	}
	for f := range entry.Field {
		if _, err := strconv.ParseUint(f, 10, 8); err == nil {
			return true
		}
	}
	return false
}

// qosDot1pTermRecords reads the recorded terms of a PCP classifier, as term id
// to PCP.
func qosDot1pTermRecords(d *db.DB, name string) map[string]string {
	terms := map[string]string{}
	if d == nil {
		return terms
	}
	ts := &db.TableSpec{Name: qosUmfClassifierTerm}
	keys, err := d.GetKeysByPattern(ts, name+"|*")
	if err != nil {
		return terms
	}
	for _, key := range keys {
		if len(key.Comp) != 2 || key.Comp[0] != name {
			continue
		}
		if row, err := d.GetEntry(ts, key); err == nil && row.Field["pcp"] != "" {
			terms[key.Comp[1]] = row.Field["pcp"]
		}
	}
	return terms
}

// qosDot1pClassifierInDb reports whether CONFIG_DB holds a classifier as one
// matching on PCP.
func qosDot1pClassifierInDb(d *db.DB, name string) bool {
	if d == nil || name == "" {
		return false
	}
	if qosDscpMapHasValues(d, name) || qosPolicedClassifierInDb(d, name) {
		return false
	}
	umf, err := d.GetEntry(&db.TableSpec{Name: qosUmfClassifier}, db.Key{Comp: []string{name}})
	if err != nil {
		return false
	}
	if umf.Field["type"] == qosUmfClassifierEt {
		return true
	}
	if _, err := d.GetEntry(&db.TableSpec{Name: qosDot1pMapTbl}, db.Key{Comp: []string{name}}); err == nil {
		return true
	}
	return len(qosDot1pTermRecords(d, name)) > 0
}

// qosDot1pClassifiersInDb lists the classifiers CONFIG_DB holds as ones
// matching on PCP.
func qosDot1pClassifiersInDb(d *db.DB) []string {
	names := []string{}
	if d == nil {
		return names
	}
	keys, err := d.GetKeys(&db.TableSpec{Name: qosUmfClassifier})
	if err != nil {
		return names
	}
	for _, k := range keys {
		if k.Len() == 1 && qosDot1pClassifierInDb(d, k.Get(0)) {
			names = append(names, k.Get(0))
		}
	}
	return names
}

// qosClassifierIsDot1p reports whether a classifier matches on PCP, by the
// request when it carries the classifier and otherwise by CONFIG_DB.
func qosClassifierIsDot1p(inParams XfmrParams, name string) bool {
	qosObj := getQosRoot(inParams.ygRoot)
	if qosObj != nil && qosObj.Classifiers != nil {
		if qosClassifierRequestIsDot1p(qosObj.Classifiers.Classifier[name]) {
			return true
		}
	}
	return qosDot1pClassifierInDb(inParams.d, name)
}

// qosDot1pIntfKeyType is the interface classifier list key a PCP classifier
// is reported under. The list has no key for Ethernet, and the map applies to
// every frame the interface takes in, so it follows the classifier's type.
func qosDot1pIntfKeyType(d *db.DB, name string) qosIntfClsType {
	if d != nil {
		if umf, err := d.GetEntry(&db.TableSpec{Name: qosUmfClassifier}, db.Key{Comp: []string{name}}); err == nil &&
			umf.Field["type"] == "ipv6" {
			return qosIntfClsIPv6
		}
	}
	return qosIntfClsIPv4
}

// qosRequestReplacesTerm reports whether the request is a replace aimed at one
// term, which rewrites the classifier's map row with that term alone.
func qosRequestReplacesTerm(inParams XfmrParams) bool {
	return inParams.oper == REPLACE && NewPathInfo(inParams.requestUri).Var("id") != ""
}

// qosDot1pEffectiveTerms is the term id to PCP view of a classifier once the
// request is applied: the recorded terms overlaid with those of the request,
// or only those of the request for a replace of the whole classifier.
func qosDot1pEffectiveTerms(inParams XfmrParams, name string,
	clsObj *ocbinds.OpenconfigQos_Qos_Classifiers_Classifier) map[string]string {

	terms := map[string]string{}
	wholeReplace := inParams.oper == REPLACE && NewPathInfo(inParams.requestUri).Var("id") == ""
	if !wholeReplace {
		terms = qosDot1pTermRecords(inParams.d, name)
	}
	if clsObj != nil && clsObj.Terms != nil {
		for termId, term := range clsObj.Terms.Term {
			if pcp := qosTermPcp(term); pcp != nil {
				terms[termId] = strconv.Itoa(int(*pcp))
			}
		}
	}
	return terms
}

// qosDot1pValidate refuses the requests a DOT1P_TO_TC_MAP cannot carry out.
func qosDot1pValidate(inParams XfmrParams, name string,
	clsObj *ocbinds.OpenconfigQos_Qos_Classifiers_Classifier) error {

	if qosDscpMapHasValues(inParams.d, name) || qosPolicedClassifierInDb(inParams.d, name) {
		return tlerr.InvalidArgsError{Format: fmt.Sprintf(
			"Classifier %s matches on DSCP or IP fields; pcp terms cannot join it", name)}
	}
	if clsObj != nil && clsObj.Terms != nil {
		for termId, term := range clsObj.Terms.Term {
			if !qosTermMatchesBeyondPcp(term) {
				continue
			}
			if qosTermPcp(term) != nil {
				return tlerr.InvalidArgsError{Format: fmt.Sprintf(
					"Classifier term %s matches on pcp, which takes no other condition and no remark", termId)}
			}
			return tlerr.InvalidArgsError{Format: fmt.Sprintf(
				"Classifier %s matches on pcp, so term %s can match on nothing else", name, termId)}
		}
	}
	byPcp := map[string]string{}
	for termId, pcp := range qosDot1pEffectiveTerms(inParams, name, clsObj) {
		if other, ok := byPcp[pcp]; ok {
			a, b := other, termId
			if b < a {
				a, b = b, a
			}
			return tlerr.InvalidArgsError{Format: fmt.Sprintf(
				"Classifier terms %s and %s both match pcp %s", a, b, pcp)}
		}
		byPcp[pcp] = termId
	}
	return nil
}

func qosDot1pUmfType(inParams XfmrParams, name string,
	clsObj *ocbinds.OpenconfigQos_Qos_Classifiers_Classifier) string {

	if clsObj != nil && clsObj.Config != nil {
		switch clsObj.Config.Type {
		case ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Config_Type_IPV4:
			return "ipv4"
		case ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Config_Type_IPV6:
			return "ipv6"
		case ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Config_Type_ETHERNET:
			return qosUmfClassifierEt
		}
	}
	if row, err := inParams.d.GetEntry(&db.TableSpec{Name: qosUmfClassifier},
		db.Key{Comp: []string{name}}); err == nil && row.Field["type"] != "" {
		return row.Field["type"]
	}
	return qosUmfClassifierEt
}

// qosDot1pClassifierWrite realizes one classifier, or one of its terms, of a
// classifier matching on PCP.
func qosDot1pClassifierWrite(inParams XfmrParams, name, termId string,
	clsObj *ocbinds.OpenconfigQos_Qos_Classifiers_Classifier, resMap map[string]map[string]db.Value) error {

	if err := qosDot1pValidate(inParams, name, clsObj); err != nil {
		return err
	}

	qosMergeTable(resMap, qosUmfClassifier, map[string]db.Value{
		name: {Field: map[string]string{"type": qosDot1pUmfType(inParams, name, clsObj)}},
	})

	/*
	 * A classifier written before its terms is held as an empty DSCP map,
	 * which would otherwise keep it reading back as a DSCP classifier.
	 */
	if _, err := inParams.d.GetEntry(&db.TableSpec{Name: "DSCP_TO_TC_MAP"},
		db.Key{Comp: []string{name}}); err == nil && !qosDscpMapHasValues(inParams.d, name) &&
		!qosDscpMapBoundToIntf(inParams.d, name) {
		qosStageDelete(inParams, "DSCP_TO_TC_MAP", name, db.Value{Field: map[string]string{}})
	}

	mapRow, mapErr := inParams.d.GetEntry(&db.TableSpec{Name: qosDot1pMapTbl}, db.Key{Comp: []string{name}})
	records := qosDot1pTermRecords(inParams.d, name)
	effective := qosDot1pEffectiveTerms(inParams, name, clsObj)
	usedElsewhere := func(pcp, except string) bool {
		for id, p := range effective {
			if id != except && p == pcp {
				return true
			}
		}
		return false
	}

	var term *ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Terms_Term
	if termId != "" && clsObj.Terms != nil {
		term = clsObj.Terms.Term[termId]
	}
	if term == nil {
		// A replace of the classifier drops the terms it no longer carries.
		if termId == "" && inParams.oper == REPLACE && !qosRequestReplacesTerm(inParams) {
			stale := db.Value{Field: map[string]string{}}
			for id, pcp := range records {
				if _, kept := effective[id]; kept {
					continue
				}
				qosStageDelete(inParams, qosUmfClassifierTerm, name+"|"+id, db.Value{Field: map[string]string{}})
				if _, mapped := mapRow.Field[pcp]; mapErr == nil && mapped && !usedElsewhere(pcp, id) {
					stale.Field[pcp] = ""
				}
			}
			if len(stale.Field) > 0 {
				qosStageFieldDelete(inParams, qosDot1pMapTbl, name, stale)
			}
		}
		return nil
	}

	pcp := ""
	if p := qosTermPcp(term); p != nil {
		pcp = strconv.Itoa(int(*p))
	} else if rec, ok := records[termId]; ok && !qosRequestReplacesTerm(inParams) {
		// An update of the actions alone keeps the match recorded for the term.
		pcp = rec
	}
	if pcp == "" {
		return tlerr.InvalidArgsError{Format: "Classifier term " + termId + " has no pcp"}
	}

	qosMergeTable(resMap, qosUmfClassifierTerm, map[string]db.Value{
		name + "|" + termId: {Field: map[string]string{"pcp": pcp}},
	})

	row := db.Value{Field: map[string]string{}}
	oldPcp := records[termId]
	switch {
	case qosTermHasTargetGroup(term):
		tc, err := qosTargetGroupToTc(inParams, *term.Actions.Config.TargetGroup)
		if err != nil {
			return err
		}
		row.Field[pcp] = tc
	case oldPcp != "" && mapErr == nil && mapRow.Field[oldPcp] != "" && inParams.oper != REPLACE:
		// A term moved to another PCP keeps the forwarding group it had.
		row.Field[pcp] = mapRow.Field[oldPcp]
	}

	if oldPcp != "" && oldPcp != pcp && mapErr == nil && inParams.oper != REPLACE {
		if _, mapped := mapRow.Field[oldPcp]; mapped && !usedElsewhere(oldPcp, termId) {
			qosStageFieldDelete(inParams, qosDot1pMapTbl, name, db.Value{Field: map[string]string{oldPcp: ""}})
		}
	}

	// A replace aimed at this term rewrites the map row whole.
	if qosRequestReplacesTerm(inParams) && mapErr == nil {
		for id, p := range effective {
			if id == termId {
				continue
			}
			if tc, ok := mapRow.Field[p]; ok {
				if _, set := row.Field[p]; !set {
					row.Field[p] = tc
				}
			}
		}
	}

	if len(row.Field) > 0 {
		qosMergeTable(resMap, qosDot1pMapTbl, map[string]db.Value{name: row})
	}
	log.V(lvl.DEBUG).Infof("qosDot1pClassifierWrite: classifier %v term %v pcp %v map %v", name, termId, pcp, row.Field)
	return nil
}

// qosDscpMapBoundToIntf reports whether an interface binds a DSCP map.
func qosDscpMapBoundToIntf(d *db.DB, name string) bool {
	ts := &db.TableSpec{Name: "PORT_QOS_MAP"}
	keys, err := d.GetKeys(ts)
	if err != nil {
		return false
	}
	for _, k := range keys {
		if entry, err := d.GetEntry(ts, k); err == nil && entry.Field["dscp_to_tc_map"] == name {
			return true
		}
	}
	return false
}

// qosDot1pClassifierRemove adds the removal of a whole PCP classifier.
func qosDot1pClassifierRemove(d *db.DB, name string, resMap map[string]map[string]db.Value, keepUmf bool) {
	empty := func() db.Value { return db.Value{Field: map[string]string{}} }
	if _, err := d.GetEntry(&db.TableSpec{Name: qosDot1pMapTbl}, db.Key{Comp: []string{name}}); err == nil {
		qosMergeTable(resMap, qosDot1pMapTbl, map[string]db.Value{name: empty()})
	}
	if !keepUmf {
		if _, err := d.GetEntry(&db.TableSpec{Name: qosUmfClassifier}, db.Key{Comp: []string{name}}); err == nil {
			qosMergeTable(resMap, qosUmfClassifier, map[string]db.Value{name: empty()})
		}
	}
	rows := map[string]db.Value{}
	for id := range qosDot1pTermRecords(d, name) {
		rows[name+"|"+id] = empty()
	}
	if len(rows) > 0 {
		qosMergeTable(resMap, qosUmfClassifierTerm, rows)
	}
}

// qosDot1pClassifierDelete removes a PCP classifier, its terms, or one term.
func qosDot1pClassifierDelete(inParams XfmrParams, name, termId string) (map[string]map[string]db.Value, error) {
	resMap := make(map[string]map[string]db.Value)
	targetUriPath, err := getYangPathFromUri(inParams.uri)
	if err != nil {
		return resMap, err
	}

	switch {
	case termId != "" && targetUriPath != qosClsTermPath:
		return resMap, tlerr.NotSupportedError{Format: "Deleting part of classifier term " + termId +
			" is not supported; delete the term instead"}
	case termId != "":
		records := qosDot1pTermRecords(inParams.d, name)
		mapRow, mapErr := inParams.d.GetEntry(&db.TableSpec{Name: qosDot1pMapTbl}, db.Key{Comp: []string{name}})
		pcp, recorded := records[termId]
		if recorded {
			resMap[qosUmfClassifierTerm] = map[string]db.Value{name + "|" + termId: {Field: map[string]string{}}}
		} else {
			// A mapped value no term records stands as a term whose id is the value.
			pcp = termId
			for _, p := range records {
				if p == pcp {
					return resMap, nil
				}
			}
		}
		if mapErr != nil {
			return resMap, nil
		}
		if _, mapped := mapRow.Field[pcp]; !mapped {
			return resMap, nil
		}
		for id, p := range records {
			if id != termId && p == pcp {
				return resMap, nil
			}
		}
		resMap[qosDot1pMapTbl] = map[string]db.Value{name: {Field: map[string]string{pcp: ""}}}
	case targetUriPath == qosClsTermsPath:
		qosDot1pClassifierRemove(inParams.d, name, resMap, true)
	default:
		qosDot1pClassifierRemove(inParams.d, name, resMap, false)
	}
	return resMap, nil
}

// qosDot1pTerms lists the terms of a PCP classifier as term id to PCP: the
// recorded terms, and a term for each mapped value none of them covers.
func qosDot1pTerms(d *db.DB, name string, mapRow db.Value) map[string]string {
	terms := qosDot1pTermRecords(d, name)
	covered := map[string]bool{}
	for _, p := range terms {
		covered[p] = true
	}
	for p := range mapRow.Field {
		if v, err := strconv.ParseUint(p, 10, 8); err != nil || v > 7 || covered[p] {
			continue
		}
		if _, clash := terms[p]; !clash {
			terms[p] = p
		}
	}
	return terms
}

// qosFillDot1pClassifiers reads back the classifiers matching on PCP, and
// reports how many it added.
func qosFillDot1pClassifiers(inParams XfmrParams, classifiers *ocbinds.OpenconfigQos_Qos_Classifiers,
	name string) (int, error) {

	names := []string{}
	if name != "" {
		if qosDot1pClassifierInDb(inParams.d, name) {
			names = append(names, name)
		}
	} else {
		names = qosDot1pClassifiersInDb(inParams.d)
	}

	added := 0
	for _, clsName := range names {
		clsObj, ok := classifiers.Classifier[clsName]
		if !ok {
			var err error
			if clsObj, err = classifiers.NewClassifier(clsName); err != nil {
				return added, err
			}
		}
		ygot.BuildEmptyTree(clsObj)
		if clsObj.Config == nil {
			clsObj.Config = &ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Config{}
		}
		if clsObj.State == nil {
			clsObj.State = &ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_State{}
		}
		if clsObj.Terms == nil {
			clsObj.Terms = &ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Terms{}
		}

		nameCopy := clsName
		clsObj.Name = &nameCopy
		clsObj.Config.Name = &nameCopy
		clsObj.State.Name = &nameCopy
		clsType := ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Config_Type_ETHERNET
		if umf, err := inParams.d.GetEntry(&db.TableSpec{Name: qosUmfClassifier},
			db.Key{Comp: []string{clsName}}); err == nil {
			switch umf.Field["type"] {
			case "ipv4":
				clsType = ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Config_Type_IPV4
			case "ipv6":
				clsType = ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Config_Type_IPV6
			}
		}
		clsObj.Config.Type = clsType
		clsObj.State.Type = clsType

		mapRow, _ := inParams.d.GetEntry(&db.TableSpec{Name: qosDot1pMapTbl}, db.Key{Comp: []string{clsName}})
		for termId, pcpStr := range qosDot1pTerms(inParams.d, clsName, mapRow) {
			v, err := strconv.ParseUint(pcpStr, 10, 8)
			if err != nil {
				continue
			}
			if err := qosFillDot1pTerm(inParams, clsObj, termId, uint8(v), mapRow.Field[pcpStr]); err != nil {
				return added, err
			}
		}
		added++
	}
	return added, nil
}

func qosFillDot1pTerm(inParams XfmrParams, clsObj *ocbinds.OpenconfigQos_Qos_Classifiers_Classifier,
	termId string, pcp uint8, tc string) error {

	term, ok := clsObj.Terms.Term[termId]
	if !ok {
		var err error
		if term, err = clsObj.Terms.NewTerm(termId); err != nil {
			return err
		}
	}
	ygot.BuildEmptyTree(term)
	if term.Config == nil {
		term.Config = &ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Terms_Term_Config{}
	}
	if term.State == nil {
		term.State = &ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Terms_Term_State{}
	}
	if term.Conditions == nil {
		term.Conditions = &ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Terms_Term_Conditions{}
	}
	if term.Conditions.L2 == nil {
		term.Conditions.L2 = &ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Terms_Term_Conditions_L2{}
	}
	if term.Conditions.L2.Config == nil {
		term.Conditions.L2.Config = &ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Terms_Term_Conditions_L2_Config{}
	}
	if term.Conditions.L2.State == nil {
		term.Conditions.L2.State = &ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Terms_Term_Conditions_L2_State{}
	}

	idCfg, idState := termId, termId
	term.Id = &idCfg
	term.Config.Id = &idCfg
	term.State.Id = &idState
	pcpCfg, pcpState := pcp, pcp
	term.Conditions.L2.Config.Pcp = &pcpCfg
	term.Conditions.L2.State.Pcp = &pcpState

	if tc == "" {
		return nil
	}
	fwdGroup := get_fwd_group_from_priority(inParams, tc)
	if fwdGroup == "" {
		return nil
	}
	if term.Actions == nil {
		term.Actions = &ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Terms_Term_Actions{}
	}
	if term.Actions.Config == nil {
		term.Actions.Config = &ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Terms_Term_Actions_Config{}
	}
	if term.Actions.State == nil {
		term.Actions.State = &ocbinds.OpenconfigQos_Qos_Classifiers_Classifier_Terms_Term_Actions_State{}
	}
	fgCfg, fgState := fwdGroup, fwdGroup
	term.Actions.Config.TargetGroup = &fgCfg
	term.Actions.State.TargetGroup = &fgState
	return nil
}

// fill_intf_dot1p_classifier reports the PCP classifier bound to an
// interface, under the list key its type gives, unless a DSCP map bound to
// the interface already holds that key.
func fill_intf_dot1p_classifier(inParams XfmrParams,
	intfObj *ocbinds.OpenconfigQos_Qos_Interfaces_Interface, ifName string,
	wantType qosIntfClsType, filled map[qosIntfClsType]bool) error {

	entry, err := inParams.d.GetEntry(&db.TableSpec{Name: "PORT_QOS_MAP"}, db.Key{Comp: []string{ifName}})
	if err != nil {
		return nil
	}
	name := entry.Field[qosDot1pIntfField]
	if name == "" || !qosDot1pClassifierInDb(inParams.d, name) {
		return nil
	}
	clsType := qosDot1pIntfKeyType(inParams.d, name)
	if (wantType != qosIntfClsAny && clsType != wantType) || filled[clsType] {
		return nil
	}
	if err := fill_intf_classifier(intfObj, clsType, name); err != nil {
		return err
	}
	filled[clsType] = true
	return nil
}
