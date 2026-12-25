package skydemon

const (
	codeFileTooLarge     = "file_too_large"
	codeInvalidXML       = "invalid_route_xml"
	codeDTD              = "dtd_not_allowed"
	codeTooManyElements  = "too_many_elements"
	codeWrongRoot        = "wrong_root_element"
	codeMissingRoute     = "missing_route"
	codeDuplicate        = "duplicate_element"
	codeEmptyRoute       = "empty_route"
	codeTooManyLegs      = "too_many_legs"
	codeUnsupportedLeg   = "unsupported_leg"
	codeMissingCoords    = "missing_coordinates"
	codeInvalidCoords    = "invalid_coordinates"
	codeMissingLevel     = "missing_level"
	codeInvalidLevel     = "invalid_level"
	codeMissingPointType = "missing_point_type"
	codeInvalidPointType = "invalid_point_type"
	codeUnsupportedRules = "unsupported_flight_rules"
	codeInvalidETD       = "invalid_etd_filetime"
	codeGPXMismatch      = "gpx_flightplan_mismatch"
)

// Error is the rejection of a route file. Its message never contains text of the file.
type Error struct {
	// Code is the stable identifier of the rejection.
	Code string
	// Field is the request field of the rejected file.
	Field string
	// Message tells the pilot what is wrong.
	Message string
}

// Error returns the message of the rejection.
func (e *Error) Error() string { return e.Message }
