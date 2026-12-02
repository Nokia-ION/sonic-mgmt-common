////////////////////////////////////////////////////////////////////////////////
//                                                                            //
//  Copyright 2026 Nokia.                                                     //
//                                                                            //
//  Licensed under the Apache License, Version 2.0 (the "License");           //
//  you may not use this file except in compliance with the License.          //
//  You may obtain a copy of the License at                                   //
//                                                                            //
//     http://www.apache.org/licenses/LICENSE-2.0                             //
//                                                                            //
//  Unless required by applicable law or agreed to in writing, software        //
//  distributed under the License is distributed on an "AS IS" BASIS,         //
//  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or           //
//  implied.                                                                  //
//  See the License for the specific language governing permissions and       //
//  limitations under the License.                                            //
//                                                                            //
////////////////////////////////////////////////////////////////////////////////

package transformer

import (
	"reflect"
	"testing"

	"github.com/Azure/sonic-mgmt-common/translib/ocbinds"
	"github.com/openconfig/ygot/ygot"
)

// qosTestQos is a QoS tree numbering queueIds and carrying policy, whose
// sequence i drains the queues seqInputs[i].
func qosTestQos(queueIds map[string]uint8, policy string, seqInputs [][]string) *ocbinds.OpenconfigQos_Qos {
	q := &ocbinds.OpenconfigQos_Qos{}
	if len(queueIds) > 0 {
		q.Queues = &ocbinds.OpenconfigQos_Qos_Queues{}
		for name, id := range queueIds {
			queue, _ := q.Queues.NewQueue(name)
			queue.Config = &ocbinds.OpenconfigQos_Qos_Queues_Queue_Config{Name: ygot.String(name), QueueId: ygot.Uint8(id)}
		}
	}
	if policy != "" {
		q.SchedulerPolicies = &ocbinds.OpenconfigQos_Qos_SchedulerPolicies{}
		sp, _ := q.SchedulerPolicies.NewSchedulerPolicy(policy)
		sp.Schedulers = &ocbinds.OpenconfigQos_Qos_SchedulerPolicies_SchedulerPolicy_Schedulers{}
		for seq, ids := range seqInputs {
			s, _ := sp.Schedulers.NewScheduler(uint32(seq))
			s.Inputs = &ocbinds.OpenconfigQos_Qos_SchedulerPolicies_SchedulerPolicy_Schedulers_Scheduler_Inputs{}
			for _, id := range ids {
				in, _ := s.Inputs.NewInput(id)
				in.Config = &ocbinds.OpenconfigQos_Qos_SchedulerPolicies_SchedulerPolicy_Schedulers_Scheduler_Inputs_Input_Config{Id: ygot.String(id)}
			}
		}
	}
	return q
}

func TestQosMergeQueueIds(t *testing.T) {
	dst := map[string]map[string]string{
		CPU:         {},
		FRONT_PANEL: {"BE1": "0", "BE0": "1", "NC1": "6"},
	}
	m := map[string]map[string]string{FRONT_PANEL: {"BE1": "1", "AF1": "3"}}
	qosMergeQueueIds(dst, m)
	want := map[string]string{"BE1": "1", "AF1": "3", "NC1": "6"}
	if !reflect.DeepEqual(dst[FRONT_PANEL], want) {
		t.Errorf("merged front panel queues = %v, want %v", dst[FRONT_PANEL], want)
	}
	if len(dst[CPU]) != 0 {
		t.Errorf("merged CPU queues = %v, want none", dst[CPU])
	}
}

func TestBuildQueueNameToIdMapKeepsGivenIds(t *testing.T) {
	queueMapMutex.Lock()
	savedMap, savedGiven := ocQueueHwQueueMap, ocQueueGivenIds
	ocQueueHwQueueMap, ocQueueGivenIds = nil, nil
	queueMapMutex.Unlock()
	defer func() {
		queueMapMutex.Lock()
		ocQueueHwQueueMap, ocQueueGivenIds = savedMap, savedGiven
		queueMapMutex.Unlock()
	}()

	check := func(step string, want map[string]string) {
		t.Helper()
		queueMapMutex.RLock()
		defer queueMapMutex.RUnlock()
		if got := ocQueueHwQueueMap[FRONT_PANEL]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: front panel queues = %v, want %v", step, got, want)
		}
	}

	numbered := qosTestQos(map[string]uint8{"NC1": 6, "BE1": 1}, "", nil)
	if err := buildQueueNameToIdMap(numbered, UPDATE, false); err != nil {
		t.Fatalf("numbering update: %v", err)
	}
	check("numbering update", map[string]string{"NC1": "6", "BE1": "1"})

	shared := qosTestQos(nil, "port-pir", [][]string{{"NC1", "BE1"}})
	if err := buildQueueNameToIdMap(shared, REPLACE, false); err != nil {
		t.Fatalf("shared rate policy: %v", err)
	}
	check("shared rate policy", map[string]string{"NC1": "6", "BE1": "1"})

	// Sequences 0 to 2 derive queues 2 to 0. AF2 would derive queue 1, which BE1 holds.
	perQueue := qosTestQos(nil, "queue-pir", [][]string{{"NC1"}, {"AF2"}, {"BE1"}})
	if err := buildQueueNameToIdMap(perQueue, REPLACE, false); err != nil {
		t.Fatalf("per queue policy: %v", err)
	}
	check("per queue policy", map[string]string{"NC1": "6", "BE1": "1"})

	withAF1 := qosTestQos(nil, "queue-pir", [][]string{{"NC1"}, {"AF1"}, {"AF2"}, {"BE1"}})
	if err := buildQueueNameToIdMap(withAF1, REPLACE, false); err != nil {
		t.Fatalf("policy deriving a free queue: %v", err)
	}
	check("policy deriving a free queue", map[string]string{"NC1": "6", "BE1": "1", "AF1": "2"})

	if err := buildQueueNameToIdMap(perQueue, REPLACE, true); err != nil {
		t.Fatalf("replace of the whole tree: %v", err)
	}
	check("replace of the whole tree", map[string]string{"NC1": "2", "AF2": "1", "BE1": "0"})
	if given := qosGivenQueueIds(); len(given[FRONT_PANEL]) != 0 {
		t.Errorf("replace of the whole tree kept given queues %v", given[FRONT_PANEL])
	}
}
