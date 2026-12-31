package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	admission "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	claimpkg "github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/kube-scheduler/claim"
	corev1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

const (
	testMultiCardNode = "node-a"
)

type selectionHookFunc func(request selectionRequest) (status int, body []byte, handled bool)

type multiCardAdmissionFixture struct {
	server       *httptest.Server
	store        *lease.Store
	source       *mutableCardSource
	nodeZones    map[string]string
	client       *admissionclient.Client
	selection    *selectionHTTPClient
	clock        *int64
	mu           sync.Mutex
	calls        []selectionRequest
	hook         selectionHookFunc
	failActivate int
	failBind     int
}

func multiCardTestCards() []model.Card {
	return []model.Card{
		{ID: "card-a", Node: testMultiCardNode, Form: model.FormTimeSlice, SliceCount: 4, UsedSlices: 0, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 0, MeasuredAtMillis: 1000},
		{ID: "card-b", Node: testMultiCardNode, Form: model.FormTimeSlice, SliceCount: 4, UsedSlices: 0, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 0, MeasuredAtMillis: 1000},
	}
}

func multiCardDeviceForCard(cardID string) string {
	switch cardID {
	case "card-a":
		return "gpu-0"
	case "card-b":
		return "gpu-1"
	default:
		return ""
	}
}

func newMultiCardAdmissionFixture(t *testing.T) *multiCardAdmissionFixture {
	t.Helper()
	return newMultiCardAdmissionFixtureWith(t, multiCardTestCards(), admission.StaticDeviceSource{
		{PoolID: testMultiCardNode, DeviceID: "gpu-0", CardID: "card-a"},
		{PoolID: testMultiCardNode, DeviceID: "gpu-1", CardID: "card-b"},
	}, nil)
}

func newMultiCardAdmissionFixtureWith(t *testing.T, cards []model.Card, devices admission.StaticDeviceSource, nodeZones map[string]string) *multiCardAdmissionFixture {
	t.Helper()
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableCardSource{cards: cards}
	clock := new(int64)
	*clock = 1500
	handler, err := admission.NewActiveHandler(admission.Config{
		Store:     store,
		Gate:      reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards:     source,
		Devices:   devices,
		NodeZones: nodeZones,
		Callers: []admission.Caller{
			{Name: "owner", Token: "owner-token"},
			{Name: "observer", Token: "observer-token", EvidenceObserver: true},
		},
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return *clock },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	fixture := &multiCardAdmissionFixture{store: store, source: source, nodeZones: nodeZones, clock: clock}
	fixture.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == multiCardSelectionPath && r.Method == http.MethodPost {
			fixture.handleSelection(t, w, r, handler)
			return
		}
		if r.URL.Path == "/bind" {
			if fixture.takeBindFailure() {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":"injected bind failure"}`))
				return
			}
		}
		if r.URL.Path == "/activate" {
			if fixture.takeActivationFailure() {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":"activation_rejected: injected failure","code":"activation_rejected"}`))
				return
			}
		}
		handler.Mux().ServeHTTP(w, r)
	}))
	t.Cleanup(fixture.server.Close)
	fixture.client, err = admissionclient.New(fixture.server.URL, "owner-token")
	if err != nil {
		t.Fatal(err)
	}
	fixture.selection, err = newSelectionHTTPClient(fixture.server.URL, "owner-token", nil)
	if err != nil {
		t.Fatal(err)
	}
	return fixture
}

func (f *multiCardAdmissionFixture) setSelectionHook(hook selectionHookFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hook = hook
}

func (f *multiCardAdmissionFixture) failNextActivation() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failActivate++
}

func (f *multiCardAdmissionFixture) takeActivationFailure() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failActivate <= 0 {
		return false
	}
	f.failActivate--
	return true
}

func (f *multiCardAdmissionFixture) failNextBind() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failBind++
}

func (f *multiCardAdmissionFixture) takeBindFailure() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failBind <= 0 {
		return false
	}
	f.failBind--
	return true
}

func (f *multiCardAdmissionFixture) selectionCalls() []selectionRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]selectionRequest(nil), f.calls...)
}

func (f *multiCardAdmissionFixture) handleSelection(t *testing.T, w http.ResponseWriter, r *http.Request, handler *admission.Handler) {
	t.Helper()
	body, err := readLimitedBody(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var request selectionRequest
	if err := json.Unmarshal(body, &request); err != nil {
		http.Error(w, "decode selection request: "+err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.calls = append(f.calls, request)
	hook := f.hook
	f.mu.Unlock()
	if hook != nil {
		status, responseBody, handled := hook(request)
		if handled {
			w.Header().Set("Content-Type", "application/json")
			if status == 0 {
				status = http.StatusOK
			}
			w.WriteHeader(status)
			_, _ = w.Write(responseBody)
			return
		}
	}
	cards, err := f.source.Cards(0)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	lastStatus := http.StatusConflict
	lastBody := []byte(`{"error":"card_occupied: no feasible synthetic card","code":"card_occupied"}`)
	for _, card := range cards {
		device := multiCardDeviceForCard(card.ID)
		if device == "" {
			continue
		}
		if request.Zone != "" && f.nodeZones != nil && f.nodeZones[card.Node] != request.Zone {
			continue
		}
		reserve := admission.AdmitRequest{
			Pod:  protocol.Pod{ID: request.Pod.ID, Slices: request.Pod.Slices, MemoryMiB: request.Pod.MemoryMiB},
			Node: card.Node, CardID: card.ID, DeviceID: card.Node + "/" + device,
			ClaimID: request.ClaimID, AllocationID: request.AllocationID,
			Source: request.Source, RequestID: request.RequestID,
		}
		payload, err := json.Marshal(reserve)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		inner := httptest.NewRequest(http.MethodPost, "/reserve", bytes.NewReader(payload))
		inner.Header.Set("Content-Type", "application/json")
		if auth := r.Header.Get("Authorization"); auth != "" {
			inner.Header.Set("Authorization", auth)
		}
		recorder := httptest.NewRecorder()
		handler.Mux().ServeHTTP(recorder, inner)
		if recorder.Code == http.StatusOK {
			lastStatus = recorder.Code
			lastBody = recorder.Body.Bytes()
			break
		}
		lastStatus = recorder.Code
		lastBody = recorder.Body.Bytes()
		if recorder.Code != http.StatusConflict {
			break
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(lastStatus)
	_, _ = w.Write(lastBody)
}

func readLimitedBody(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, fmt.Errorf("missing request body")
	}
	return io.ReadAll(io.LimitReader(r.Body, 1<<20))
}

func multiCardEnrolledPod(name, uid string) *corev1.Pod {
	claimName := claimpkg.DeterministicClaimName("default", name)
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "default", UID: types.UID(uid), ResourceVersion: "1",
			Annotations: map[string]string{
				multiCardModeAnnotation:      multiCardModeValue,
				extender.AnnotationSlices:    "1",
				extender.AnnotationMemoryMiB: "1024",
			},
		},
		Spec: corev1.PodSpec{
			SchedulingGates: []corev1.PodSchedulingGate{{Name: schedulingGateName}},
			ResourceClaims:  []corev1.PodResourceClaim{{Name: multiCardClaimReferenceName, ResourceClaimName: &claimName}},
			Containers: []corev1.Container{{
				Name: "workload",
				Resources: corev1.ResourceRequirements{
					Claims: []corev1.ResourceClaim{{Name: multiCardClaimReferenceName}},
				},
			}},
		},
	}
}

func newMultiCardFakeKube(t *testing.T, objects ...runtime.Object) (*k8sfake.Clientset, *multiCardClaimRecorder) {
	t.Helper()
	kube := k8sfake.NewSimpleClientset(objects...)
	recorder := &multiCardClaimRecorder{}
	counter := 0
	kube.PrependReactor("create", "resourceclaims", func(action k8stesting.Action) (bool, runtime.Object, error) {
		create := action.(k8stesting.CreateAction)
		claim, ok := create.GetObject().(*resourceapi.ResourceClaim)
		if !ok {
			return false, nil, nil
		}
		if claim.UID == "" {
			counter++
			claim.UID = types.UID(fmt.Sprintf("claim-uid-%d", counter))
		}
		recorder.recordCreate(claim.Name)
		return false, nil, nil
	})
	kube.PrependReactor("delete", "resourceclaims", func(action k8stesting.Action) (bool, runtime.Object, error) {
		deleteAction := action.(k8stesting.DeleteAction)
		recorder.recordDelete(deleteAction.GetNamespace(), deleteAction.GetName(), deleteAction.GetDeleteOptions())
		if options := deleteAction.GetDeleteOptions(); options.Preconditions != nil && options.Preconditions.UID != nil {
			object, err := kube.Tracker().Get(resourceapi.SchemeGroupVersion.WithResource("resourceclaims"), deleteAction.GetNamespace(), deleteAction.GetName())
			if err != nil {
				return true, nil, err
			}
			claim := object.(*resourceapi.ResourceClaim)
			if claim.UID != *options.Preconditions.UID {
				return true, nil, apierrors.NewConflict(resourceapi.Resource("resourceclaims"), claim.Name,
					fmt.Errorf("UID precondition %q does not match %q", *options.Preconditions.UID, claim.UID))
			}
		}
		return false, nil, nil
	})
	return kube, recorder
}

type multiCardClaimRecorder struct {
	mu      sync.Mutex
	creates []string
	deletes []multiCardDeleteRecord
}

type multiCardDeleteRecord struct {
	namespace string
	name      string
	options   metav1.DeleteOptions
}

func (r *multiCardClaimRecorder) recordCreate(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.creates = append(r.creates, name)
}

func (r *multiCardClaimRecorder) recordDelete(namespace, name string, options metav1.DeleteOptions) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deletes = append(r.deletes, multiCardDeleteRecord{namespace: namespace, name: name, options: options})
}

func (r *multiCardClaimRecorder) createCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.creates)
}

func (r *multiCardClaimRecorder) deleteRecords() []multiCardDeleteRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]multiCardDeleteRecord(nil), r.deletes...)
}

func newMultiCardController(t *testing.T, kube kubernetes.Interface, fixture *multiCardAdmissionFixture, clock *testClock) *Controller {
	t.Helper()
	return newMultiCardControllerAtNode(t, kube, fixture, clock, testMultiCardNode)
}

func newMultiCardControllerAtNode(t *testing.T, kube kubernetes.Interface, fixture *multiCardAdmissionFixture, clock *testClock, node string) *Controller {
	t.Helper()
	controller := newController(kube, directPodSource{client: kube, namespace: "default"}, fixture.client, node, "", 100*time.Millisecond, 400*time.Millisecond)
	controller.namespace = "default"
	if clock != nil {
		controller.now = clock.Now
	}
	controller.multiCard = &multiCardOptions{
		DriverName: "dra.gpu-reconcile.io", DeviceClassName: "gpu-reconcile",
		AttributeDomain: "gpu-reconcile.io", ClaimPrefix: claimpkg.DefaultClaimNamePrefix,
		Selection: fixture.selection,
	}
	return controller
}

func fixtureLeaseRecords(fixture *multiCardAdmissionFixture) []model.Lease {
	return fixture.store.Manager().List()
}

func statusLeaseByID(t *testing.T, fixture *multiCardAdmissionFixture, leaseID string) model.Lease {
	t.Helper()
	for _, record := range fixtureLeaseRecords(fixture) {
		if record.ID == leaseID {
			return record
		}
	}
	t.Fatalf("lease %q not found in %+v", leaseID, fixtureLeaseRecords(fixture))
	return model.Lease{}
}

func mustContain(t *testing.T, haystack, needle string) {
	t.Helper()
	if !strings.Contains(haystack, needle) {
		t.Fatalf("%q does not contain %q", haystack, needle)
	}
}
