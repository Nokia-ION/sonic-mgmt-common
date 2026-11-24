////////////////////////////////////////////////////////////////////////////////
//                                                                            //
//  Copyright 2026 Nokia                                                      //
//                                                                            //
//  Licensed under the Apache License, Version 2.0 (the "License");           //
//  you may not use this file except in compliance with the License.          //
//  You may obtain a copy of the License at                                   //
//                                                                            //
//     http://www.apache.org/licenses/LICENSE-2.0                             //
//                                                                            //
//  Unless required by applicable law or agreed to in writing, software       //
//  distributed under the License is distributed on an "AS IS" BASIS,         //
//  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.  //
//  See the License for the specific language governing permissions and       //
//  limitations under the License.                                            //
//                                                                            //
////////////////////////////////////////////////////////////////////////////////

//go:build testapp
// +build testapp

package transformer_test

// Tests for classifiers matching on the 802.1p PCP of a tagged frame:
//
//	/qos/classifiers/classifier[name]/terms/term[id]/conditions/l2/config/sonic-qos-ext:pcp
//
// Such a classifier is held in DOT1P_TO_TC_MAP and bound to an interface as
// PORT_QOS_MAP dot1p_to_tc_map. See xfmr_qos_dot1p_classifier.go.

import (
	"testing"
	"time"

	"github.com/Azure/sonic-mgmt-common/translib/db"
	"github.com/Azure/sonic-mgmt-common/translib/tlerr"
)

const qosPcpCls = "CLS_UT_PCP"

func qosPcpCleanupTbl() map[string]interface{} {
	return map[string]interface{}{
		"DOT1P_TO_TC_MAP":    map[string]interface{}{qosPcpCls: ""},
		"DSCP_TO_TC_MAP":     map[string]interface{}{qosPcpCls: ""},
		"QOS_UMF_CLASSIFIER": map[string]interface{}{qosPcpCls: ""},
		"QOS_UMF_CLASSIFIER_TERM": map[string]interface{}{
			qosPcpCls + "|p5": "", qosPcpCls + "|p6": "", qosPcpCls + "|1": "",
		},
		"PORT_QOS_MAP":  map[string]interface{}{qosRwIntf: ""},
		"QOS_FWD_GROUP": map[string]interface{}{qosRwFg: "", qosRwFg2: ""},
	}
}

func qosPcpTermUrl(id string) string {
	return qosRwClassifierUrl(qosPcpCls) + "/terms/term[id=" + id + "]"
}

func Test_qos_pcp_classifier(t *testing.T) {
	cleanuptbl := qosPcpCleanupTbl()
	unloadDB(db.ConfigDB, cleanuptbl)
	loadDB(db.ConfigDB, qosRwPreloadFwdGroup())
	time.Sleep(1 * time.Second)

	t.Log("\n\n+++++++++++++ A classifier matching on pcp ++++++++++++")
	url_body_json := `{"openconfig-qos:classifier":[{
		"name":"` + qosPcpCls + `",
		"config":{"name":"` + qosPcpCls + `","type":"ETHERNET"},
		"terms":{"term":[{
			"id":"p5",
			"config":{"id":"p5"},
			"conditions":{"l2":{"config":{"sonic-qos-ext:pcp":5}}},
			"actions":{"config":{"target-group":"` + qosRwFg + `"}}
		},{
			"id":"p6",
			"config":{"id":"p6"},
			"conditions":{"l2":{"config":{"sonic-qos-ext:pcp":6}}},
			"actions":{"config":{"target-group":"` + qosRwFg2 + `"}}
		}]}
	}]}`
	t.Run("Set classifier", processSetRequest(qosRwClassifiersUrl, url_body_json, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	expected_map := map[string]interface{}{"DOT1P_TO_TC_MAP": map[string]interface{}{
		qosPcpCls: map[string]interface{}{"5": qosRwFgTc, "6": qosRwFg2Tc}}}
	t.Run("Verify map", verifyDbResult(rclient, "DOT1P_TO_TC_MAP|"+qosPcpCls, expected_map, false))
	t.Run("Verify no DSCP map",
		verifyDbResult(rclient, "DSCP_TO_TC_MAP|"+qosPcpCls, map[string]interface{}{}, false))
	expected_map = map[string]interface{}{"QOS_UMF_CLASSIFIER": map[string]interface{}{
		qosPcpCls: map[string]interface{}{"type": "ethernet"}}}
	t.Run("Verify type recorded", verifyDbResult(rclient, "QOS_UMF_CLASSIFIER|"+qosPcpCls, expected_map, false))
	expected_map = map[string]interface{}{"QOS_UMF_CLASSIFIER_TERM": map[string]interface{}{
		qosPcpCls + "|p5": map[string]interface{}{"pcp": "5"}}}
	t.Run("Verify term recorded",
		verifyDbResult(rclient, "QOS_UMF_CLASSIFIER_TERM|"+qosPcpCls+"|p5", expected_map, false))

	t.Log("\n\n+++++++++++++ Read the terms back ++++++++++++")
	expected_get_json := `{"openconfig-qos:config":{"sonic-qos-ext:pcp":5}}`
	t.Run("Get pcp", processGetRequest(qosPcpTermUrl("p5")+"/conditions/l2/config",
		nil, expected_get_json, false))
	expected_get_json = `{"openconfig-qos:config":{"target-group":"` + qosRwFg2 + `"}}`
	t.Run("Get action", processGetRequest(qosPcpTermUrl("p6")+"/actions/config",
		nil, expected_get_json, false))
	expected_get_json = `{"openconfig-qos:type":"ETHERNET"}`
	t.Run("Get type", processGetRequest(qosRwClassifierUrl(qosPcpCls)+"/config/type",
		nil, expected_get_json, false))

	t.Log("\n\n+++++++++++++ Move a term to another pcp ++++++++++++")
	// The term keeps the forwarding group it had, since the request names none.
	url_body_json = `{"openconfig-qos:config":{"sonic-qos-ext:pcp":3}}`
	t.Run("Update pcp", processSetRequest(qosPcpTermUrl("p5")+"/conditions/l2/config",
		url_body_json, "PATCH", false, nil))
	time.Sleep(1 * time.Second)
	expected_map = map[string]interface{}{"DOT1P_TO_TC_MAP": map[string]interface{}{
		qosPcpCls: map[string]interface{}{"3": qosRwFgTc, "6": qosRwFg2Tc}}}
	t.Run("Verify term moved", verifyDbResult(rclient, "DOT1P_TO_TC_MAP|"+qosPcpCls, expected_map, false))

	t.Log("\n\n+++++++++++++ Bind it to an interface ++++++++++++")
	url_body_json = `{"openconfig-qos:classifier":[{
		"type":"IPV4",
		"config":{"type":"IPV4","name":"` + qosPcpCls + `"}}]}`
	t.Run("Bind classifier", processSetRequest(qosRwIntfClassifiersUrl(qosRwIntf),
		url_body_json, "PATCH", false, nil))
	time.Sleep(1 * time.Second)
	expected_map = map[string]interface{}{"PORT_QOS_MAP": map[string]interface{}{
		qosRwIntf: map[string]interface{}{"dot1p_to_tc_map": qosPcpCls}}}
	t.Run("Verify bound", verifyDbResult(rclient, "PORT_QOS_MAP|"+qosRwIntf, expected_map, false))
	expected_get_json = `{"openconfig-qos:classifiers":{"classifier":[{
		"type":"IPV4",
		"config":{"type":"IPV4","name":"` + qosPcpCls + `"},
		"state":{"type":"IPV4","name":"` + qosPcpCls + `"}}]}}`
	t.Run("Get binding", processGetRequest(qosRwIntfClassifiersUrl(qosRwIntf),
		nil, expected_get_json, false))

	t.Run("Unbind classifier", processDeleteRequest(qosRwIntfClassifiersUrl(qosRwIntf), false))
	time.Sleep(1 * time.Second)
	t.Run("Verify binding gone", processGetRequest(qosRwIntfClassifiersUrl(qosRwIntf),
		nil, emptyJson, false))

	t.Log("\n\n+++++++++++++ Delete one term, then the classifier ++++++++++++")
	t.Run("Delete term", processDeleteRequest(qosPcpTermUrl("p6"), false))
	time.Sleep(1 * time.Second)
	expected_map = map[string]interface{}{"DOT1P_TO_TC_MAP": map[string]interface{}{
		qosPcpCls: map[string]interface{}{"3": qosRwFgTc}}}
	t.Run("Verify term unmapped", verifyDbResult(rclient, "DOT1P_TO_TC_MAP|"+qosPcpCls, expected_map, false))
	t.Run("Verify term record gone",
		verifyDbResult(rclient, "QOS_UMF_CLASSIFIER_TERM|"+qosPcpCls+"|p6", map[string]interface{}{}, false))

	t.Run("Delete classifier", processDeleteRequest(qosRwClassifierUrl(qosPcpCls), false))
	time.Sleep(1 * time.Second)
	empty := map[string]interface{}{}
	t.Run("Verify map gone", verifyDbResult(rclient, "DOT1P_TO_TC_MAP|"+qosPcpCls, empty, false))
	t.Run("Verify type gone", verifyDbResult(rclient, "QOS_UMF_CLASSIFIER|"+qosPcpCls, empty, false))
	t.Run("Verify records gone",
		verifyDbResult(rclient, "QOS_UMF_CLASSIFIER_TERM|"+qosPcpCls+"|p5", empty, false))

	unloadDB(db.ConfigDB, cleanuptbl)
	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// Test_qos_pcp_classifier_conflicts covers the terms a DOT1P_TO_TC_MAP cannot
// hold.
func Test_qos_pcp_classifier_conflicts(t *testing.T) {
	cleanuptbl := qosPcpCleanupTbl()
	unloadDB(db.ConfigDB, cleanuptbl)
	loadDB(db.ConfigDB, qosRwPreloadFwdGroup())
	time.Sleep(1 * time.Second)

	t.Log("\n\n+++++++++++++ pcp with another condition is rejected ++++++++++++")
	url_body_json := `{"openconfig-qos:classifier":[{
		"name":"` + qosPcpCls + `",
		"config":{"name":"` + qosPcpCls + `","type":"ETHERNET"},
		"terms":{"term":[{
			"id":"1",
			"config":{"id":"1"},
			"conditions":{"l2":{"config":{"sonic-qos-ext:pcp":5}},"ipv4":{"config":{"dscp":10}}},
			"actions":{"config":{"target-group":"` + qosRwFg + `"}}
		}]}
	}]}`
	var expected_err error = tlerr.InvalidArgsError{
		Format: "Classifier term 1 matches on pcp, which takes no other condition and no remark"}
	t.Run("Set pcp and dscp", processSetRequest(qosRwClassifiersUrl, url_body_json, "PATCH", true, expected_err))
	time.Sleep(1 * time.Second)
	t.Run("Verify nothing mapped",
		verifyDbResult(rclient, "DOT1P_TO_TC_MAP|"+qosPcpCls, map[string]interface{}{}, false))

	t.Log("\n\n+++++++++++++ pcp on a DSCP classifier is rejected ++++++++++++")
	loadDB(db.ConfigDB, map[string]interface{}{
		"DSCP_TO_TC_MAP":     map[string]interface{}{qosPcpCls: map[string]interface{}{"10": qosRwFgTc}},
		"QOS_UMF_CLASSIFIER": map[string]interface{}{qosPcpCls: map[string]interface{}{"type": "ipv4"}},
	})
	time.Sleep(1 * time.Second)
	url_body_json = `{"openconfig-qos:term":[{
		"id":"1",
		"config":{"id":"1"},
		"conditions":{"l2":{"config":{"sonic-qos-ext:pcp":5}}},
		"actions":{"config":{"target-group":"` + qosRwFg + `"}}
	}]}`
	expected_err = tlerr.InvalidArgsError{
		Format: "Classifier " + qosPcpCls + " matches on DSCP or IP fields; pcp terms cannot join it"}
	t.Run("Add pcp term to DSCP classifier", processSetRequest(qosRwClassifierUrl(qosPcpCls)+"/terms",
		url_body_json, "PATCH", true, expected_err))

	unloadDB(db.ConfigDB, cleanuptbl)
	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}
