package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
)

// everyTypeField is invented aircraft type data with a value for every field.
const everyTypeField = `{
  "verification_caveat": "check the figures",
  "identity": {
    "code": "TST-ALL", "name": "Every Field", "icao_type_designator": "TSTA", "wtc": "L",
    "engine_model": "Test Engine", "propeller_model": "Test Propeller", "carburetted": true, "fiki": true,
    "icao_type_note": "type note", "carburetted_note": "carburettor note", "variants_note": "variants note",
    "variant_cruise_verified": "one variant", "poh_ref": {"section": "5"}
  },
  "limitations": {
    "max_demonstrated_crosswind_kt": 17, "mtow_kg": 1150, "mtow_native_lb": 2535, "mtow_native_kg": 1149,
    "max_ramp_kg": 1160, "max_ramp_native_lb": 2557, "max_landing_kg": 1100, "max_baggage_kg": 54,
    "max_baggage_native_lb": 120, "service_ceiling_ft": 14000, "absolute_ceiling_ft": 15000,
    "max_operating_altitude_ft": 12000, "max_operating_altitude_note": "altitude note",
    "v_speeds": {"vso_kias": 49}
  },
  "fuel": {
    "total_l": 180, "unusable_l": 8, "usable_l": 172, "total_native_gal": 47.6, "total_per_tank_l": 90,
    "unusable_native_gal": 2.1, "unusable_per_tank_l": 4, "usable_native_gal": 45.5, "usable_per_tank_l": 86,
    "primary_fuel": "AVGAS 100LL", "primary_fuel_note": "primary note", "alternate_fuel": ["UL91"],
    "alternate_fuel_note": "alternate note", "fuel_density_kg_per_l": 0.72, "fuel_density_note": "density note",
    "taxi_fuel_l": 5, "poh_taxi_fuel_l": 4, "taxi_fuel_native_lb": 8, "taxi_fuel_note": "taxi note",
    "landing_allowance_l": 4, "poh_landing_allowance_l": 3, "landing_allowance_note": "landing note"
  },
  "cruise_default": {
    "tas_kt": 114, "fuel_flow_l_h": 34, "profile": "economy", "reference_pressure_alt_ft": 4000,
    "wheel_fairings_installed": true, "tas_note": "speed note", "fuel_flow_gph": 9, "rpm": 2400, "mp_in_hg": 23
  },
  "cruise_profiles": {
    "notes": "table notes", "wheel_fairings_adjustment_kt": 2, "non_isa_correction": "one percent",
    "profiles": {"economy": {
      "label": "Economy", "power_pct": 65, "mixture": "lean", "fuel_flow_gph": 9, "fuel_flow_l_h": 34,
      "fuel_flow_skydemon_l_h": 35, "note": "profile note", "points": [{"pressure_alt_ft": 4000, "tas_kt": 114, "fuel_flow_l_h": 34}]
    }}
  },
  "sources": {"poh": "invented"}
}`

// everyRegistrationField is invented registration data with a value for every field.
const everyRegistrationField = `{
  "verification_caveat": "check the weighing",
  "variant": "test variant", "serial_number": "0001", "operator": "Test Club", "fuel_flow_factor_pct": 5,
  "type_poh_applicability_note": "applies",
  "weight_and_balance": {
    "empty_mass_kg": 725, "empty_arm_m": 2.2, "empty_mass_lb": 1598, "empty_arm_in": 86.6,
    "empty_arm_computed_m": 2.2, "empty_arm_computed_in": 86.6, "empty_moment_kg_m": 1595,
    "empty_moment_in_lb": 138387, "weighing_date": "2025-06-15", "weighing_report_in_inputs": true,
    "weighing_doc": "report 1", "wb_excel_crosscheck": "matches", "skydemon_crosscheck": "matches"
  },
  "fpl_fields": {"equipment": "S"},
  "installed_avionics_notes": ["one radio"],
  "sources": {"report": "invented"}
}`

func TestAPI_EveryAircraftFieldSurvivesImportAndSave(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "every-aircraft-field")

	// a new field of the stored data fails here until the documents above carry it
	requireEveryFieldSet[profiles.AircraftTypeData](t, everyTypeField)
	requireEveryFieldSet[profiles.RegistrationData](t, everyRegistrationField)

	imported := func(kind, data string, header map[string]any) {
		doc := decodeObject(t, data)
		for key, value := range header {
			doc[key] = value
		}
		doc["format_version"] = profiles.FormatVersion
		doc["kind"] = kind
		w := send(http.MethodPost, "/api/imports", encode(t, map[string]any{"kind": kind, "document": encode(t, doc)}))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}
	imported(profiles.KindAircraftType, everyTypeField, nil)
	imported(profiles.KindRegistration, everyRegistrationField,
		map[string]any{"registration": "OE-IMP", "type_code": "TST-ALL"})

	types := storedData(t, send(http.MethodGet, "/api/aircraft/types", ""))
	assert.JSONEq(t, everyTypeField, types["TST-ALL"].data, "imported type")
	registrations := storedData(t, send(http.MethodGet, "/api/aircraft/registrations", ""))
	assert.JSONEq(t, everyRegistrationField, registrations["OE-IMP"].data, "imported registration")

	// another code and registration, so that the save stores its own revision
	savedType := decodeObject(t, everyTypeField)
	identity, ok := savedType["identity"].(map[string]any)
	require.True(t, ok)
	identity["code"] = "TST-SAVE"
	w := send(http.MethodPost, "/api/aircraft/types", encode(t, map[string]any{
		"code": "TST-SAVE", "name": "Every Field", "data": savedType,
	}))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	types = storedData(t, send(http.MethodGet, "/api/aircraft/types", ""))
	assert.JSONEq(t, encode(t, savedType), types["TST-SAVE"].data, "saved type")

	w = send(http.MethodPost, "/api/aircraft/registrations", encode(t, map[string]any{
		"registration": "OE-SAV", "type_id": types["TST-SAVE"].id, "active": true,
		"data": decodeObject(t, everyRegistrationField),
	}))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	registrations = storedData(t, send(http.MethodGet, "/api/aircraft/registrations", ""))
	assert.JSONEq(t, everyRegistrationField, registrations["OE-SAV"].data, "saved registration")
}

// storedAircraft is the current data of an aircraft type or registration, as the API answers it.
type storedAircraft struct {
	id   string
	data string
}

// storedData reads a list answer by code or registration. It keeps the data raw, so that no field is lost in a
// type of the API.
func storedData(t *testing.T, w *httptest.ResponseRecorder) map[string]storedAircraft {
	t.Helper()

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list struct {
		Items []struct {
			ID              string `json:"id"`
			Code            string `json:"code"`
			Registration    string `json:"registration"`
			CurrentRevision struct {
				Data json.RawMessage `json:"data"`
			} `json:"current_revision"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	stored := make(map[string]storedAircraft, len(list.Items))
	for _, item := range list.Items {
		key := item.Registration
		if key == "" {
			key = item.Code
		}
		stored[key] = storedAircraft{id: item.ID, data: string(item.CurrentRevision.Data)}
	}
	return stored
}

func decodeObject(t *testing.T, raw string) map[string]any {
	t.Helper()

	var object map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &object))
	return object
}

func encode(t *testing.T, value any) string {
	t.Helper()

	raw, err := json.Marshal(value)
	require.NoError(t, err)
	return string(raw)
}

func requireEveryFieldSet[T any](t *testing.T, raw string) {
	t.Helper()

	var data T
	require.NoError(t, json.Unmarshal([]byte(raw), &data))
	requireSet(t, reflect.ValueOf(data), reflect.TypeOf(data).Name())
}

// requireSet requires a value for each field of each struct in value.
func requireSet(t *testing.T, value reflect.Value, path string) {
	t.Helper()

	require.False(t, value.IsZero(), "%s has no value", path)
	if value.Kind() == reflect.Pointer {
		requireSet(t, value.Elem(), path)
	}
	if value.Kind() == reflect.Struct {
		for i := range value.NumField() {
			requireSet(t, value.Field(i), path+"."+value.Type().Field(i).Name)
		}
	}
	if value.Kind() == reflect.Map {
		for _, key := range value.MapKeys() {
			requireSet(t, value.MapIndex(key), path+"."+key.String())
		}
	}
}
