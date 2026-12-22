package elasticache

import (
	"encoding/xml"
	"net/http"
	"net/url"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	authModePassword = "password"
	authModeNoPass   = "no-password-required"
	authModeIAM      = "iam"
)

type authenticationXML struct {
	Type          string `xml:"Type,omitempty"`
	PasswordCount int    `xml:"PasswordCount,omitempty"`
}

type userXML struct {
	XMLName              xml.Name
	UserID               string            `xml:"UserId"`
	UserName             string            `xml:"UserName"`
	Status               string            `xml:"Status"`
	Engine               string            `xml:"Engine"`
	MinimumEngineVersion string            `xml:"MinimumEngineVersion,omitempty"`
	AccessString         string            `xml:"AccessString"`
	UserGroupIDs         []string          `xml:"UserGroupIds>member"`
	Authentication       authenticationXML `xml:"Authentication"`
	ARN                  string            `xml:"ARN,omitempty"`
}

type userGroupXML struct {
	XMLName              xml.Name
	UserGroupID          string   `xml:"UserGroupId"`
	Status               string   `xml:"Status"`
	Engine               string   `xml:"Engine"`
	UserIDs              []string `xml:"UserIds>member"`
	MinimumEngineVersion string   `xml:"MinimumEngineVersion,omitempty"`
	ReplicationGroups    []string `xml:"ReplicationGroups>member"`
	ServerlessCaches     []string `xml:"ServerlessCaches>member"`
	ARN                  string   `xml:"ARN,omitempty"`
}

func toUserXML(u *cachedriver.User) userXML {
	return userXML{
		UserID: u.ID, UserName: u.Name, Status: u.Status, Engine: u.Engine, MinimumEngineVersion: u.MinimumEngineVersion,
		AccessString: u.AccessString, UserGroupIDs: u.UserGroupIDs, ARN: u.ARN,
		Authentication: authenticationXML{Type: u.AuthType, PasswordCount: u.PasswordCount},
	}
}

func toUserGroupXML(g *cachedriver.UserGroup) userGroupXML {
	return userGroupXML{
		UserGroupID: g.ID, Status: g.Status, Engine: g.Engine, UserIDs: g.UserIDs, MinimumEngineVersion: g.MinimumEngineVersion,
		ReplicationGroups: g.ReplicationGroups, ServerlessCaches: g.ServerlessCaches, ARN: g.ARN,
	}
}

type describeUsersResult struct {
	XMLName xml.Name
	Users   []userXML `xml:"Users>member"`
	Marker  string    `xml:"Marker,omitempty"`
}

type describeUserGroupsResult struct {
	XMLName    xml.Name
	UserGroups []userGroupXML `xml:"UserGroups>member"`
	Marker     string         `xml:"Marker,omitempty"`
}

// resultEnvelope wraps a result whose own XMLName is <Action>Result. The user,
// user group and describe operations return the resource's fields directly in
// the result element.
type resultEnvelope struct {
	XMLName  xml.Name
	Xmlns    string           `xml:"xmlns,attr"`
	Result   any              `xml:",any"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

// resultName is the <Action>Result element name.
func resultName(action string) xml.Name { return xml.Name{Local: action + "Result"} }

func writeResult(w http.ResponseWriter, action string, v any) {
	awsquery.WriteXMLResponse(w, resultEnvelope{
		XMLName:  xml.Name{Local: action + "Response"},
		Xmlns:    Namespace,
		Result:   v,
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) accessControl(w http.ResponseWriter) (cachedriver.AccessControl, bool) {
	ac, ok := h.cache.(cachedriver.AccessControl)
	if !ok {
		writeUnsupported(w, "users and user groups")
	}

	return ac, ok
}

// parseAuth reads the credential parameters shared by CreateUser and ModifyUser.
func parseAuth(form url.Values) (authType string, passwords []string, noPassword *bool, err error) {
	passwords = awsquery.ListStrings(form, "Passwords.member")
	noPassword = optionalBool(form, "NoPasswordRequired")

	if t := form.Get("AuthenticationMode.Type"); t != "" {
		switch t {
		case authModePassword:
			passwords = append(passwords, awsquery.ListStrings(form, "AuthenticationMode.Passwords.member")...)
		case authModeNoPass:
			authType = authModeNoPass
		case authModeIAM:
			authType = authModeIAM
		default:
			return "", nil, nil, paramValueError("Invalid value for AuthenticationMode.Type: %s", t)
		}
	}

	return authType, passwords, noPassword, nil
}

func (h *Handler) createUser(w http.ResponseWriter, r *http.Request) {
	ac, ok := h.accessControl(w)
	if !ok {
		return
	}

	authType, passwords, noPass, err := parseAuth(r.Form)
	if err != nil {
		writeErr(w, err)
		return
	}

	u, err := ac.CreateUser(r.Context(), &cachedriver.UserConfig{
		ID: r.Form.Get("UserId"), Name: r.Form.Get("UserName"), Engine: r.Form.Get("Engine"),
		AccessString: r.Form.Get("AccessString"), NoPasswordNeeded: noPass != nil && *noPass,
		Passwords: passwords, AuthType: authType, Tags: parseTags(r.Form),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeUserResult(w, "CreateUser", u)
}

func writeUserResult(w http.ResponseWriter, action string, u *cachedriver.User) {
	x := toUserXML(u)
	x.XMLName = resultName(action)
	writeResult(w, action, &x)
}

func (h *Handler) modifyUser(w http.ResponseWriter, r *http.Request) {
	ac, ok := h.accessControl(w)
	if !ok {
		return
	}

	authType, passwords, noPass, err := parseAuth(r.Form)
	if err != nil {
		writeErr(w, err)
		return
	}

	u, err := ac.ModifyUser(r.Context(), &cachedriver.UserChange{
		ID: r.Form.Get("UserId"), AccessString: optionalString(r.Form, "AccessString"),
		AppendAccessString: optionalString(r.Form, "AppendAccessString"),
		NoPasswordNeeded:   noPass, Passwords: passwords, AuthType: authType,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeUserResult(w, "ModifyUser", u)
}

func (h *Handler) deleteUser(w http.ResponseWriter, r *http.Request) {
	ac, ok := h.accessControl(w)
	if !ok {
		return
	}

	u, err := ac.DeleteUser(r.Context(), r.Form.Get("UserId"))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeUserResult(w, "DeleteUser", u)
}

func (h *Handler) describeUsers(w http.ResponseWriter, r *http.Request) {
	ac, ok := h.accessControl(w)
	if !ok {
		return
	}

	users, err := ac.DescribeUsers(r.Context(), r.Form.Get("UserId"), r.Form.Get("Engine"))
	if err != nil {
		writeErr(w, err)
		return
	}

	users, marker, err := pageWith(r.Form, "MaxRecords", "Marker", 1, maxListRecords, users)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := describeUsersResult{XMLName: resultName("DescribeUsers"), Marker: marker, Users: make([]userXML, 0, len(users))}
	for i := range users {
		out.Users = append(out.Users, toUserXML(&users[i]))
	}

	writeResult(w, "DescribeUsers", &out)
}

func (h *Handler) createUserGroup(w http.ResponseWriter, r *http.Request) {
	ac, ok := h.accessControl(w)
	if !ok {
		return
	}

	g, err := ac.CreateUserGroup(r.Context(), cachedriver.UserGroupConfig{
		ID: r.Form.Get("UserGroupId"), Engine: r.Form.Get("Engine"),
		UserIDs: awsquery.ListStrings(r.Form, "UserIds.member"), Tags: parseTags(r.Form),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeGroupResult(w, "CreateUserGroup", g)
}

func writeGroupResult(w http.ResponseWriter, action string, g *cachedriver.UserGroup) {
	x := toUserGroupXML(g)
	x.XMLName = resultName(action)
	writeResult(w, action, &x)
}

func (h *Handler) modifyUserGroup(w http.ResponseWriter, r *http.Request) {
	ac, ok := h.accessControl(w)
	if !ok {
		return
	}

	g, err := ac.ModifyUserGroup(r.Context(), cachedriver.UserGroupChange{
		ID:          r.Form.Get("UserGroupId"),
		UserIDToAdd: awsquery.ListStrings(r.Form, "UserIdsToAdd.member"),
		UserIDToRem: awsquery.ListStrings(r.Form, "UserIdsToRemove.member"),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeGroupResult(w, "ModifyUserGroup", g)
}

func (h *Handler) deleteUserGroup(w http.ResponseWriter, r *http.Request) {
	ac, ok := h.accessControl(w)
	if !ok {
		return
	}

	g, err := ac.DeleteUserGroup(r.Context(), r.Form.Get("UserGroupId"))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeGroupResult(w, "DeleteUserGroup", g)
}

func (h *Handler) describeUserGroups(w http.ResponseWriter, r *http.Request) {
	ac, ok := h.accessControl(w)
	if !ok {
		return
	}

	groups, err := ac.DescribeUserGroups(r.Context(), r.Form.Get("UserGroupId"))
	if err != nil {
		writeErr(w, err)
		return
	}

	groups, marker, err := pageWith(r.Form, "MaxRecords", "Marker", 1, maxListRecords, groups)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := describeUserGroupsResult{
		XMLName: resultName("DescribeUserGroups"), Marker: marker, UserGroups: make([]userGroupXML, 0, len(groups)),
	}
	for i := range groups {
		out.UserGroups = append(out.UserGroups, toUserGroupXML(&groups[i]))
	}

	writeResult(w, "DescribeUserGroups", &out)
}

// modifyRGUserGroups applies UserGroupIdsToAdd / UserGroupIdsToRemove of a
// ModifyReplicationGroup. It writes the error and returns false on failure.
func (h *Handler) modifyRGUserGroups(w http.ResponseWriter, r *http.Request, id string) bool {
	add := awsquery.ListStrings(r.Form, "UserGroupIdsToAdd.member")
	remove := awsquery.ListStrings(r.Form, "UserGroupIdsToRemove.member")

	if len(add) == 0 && len(remove) == 0 {
		return true
	}

	ac, ok := h.accessControl(w)
	if !ok {
		return false
	}

	if _, err := ac.ModifyReplicationGroupUserGroups(r.Context(), id, add, remove); err != nil {
		writeErr(w, err)
		return false
	}

	return true
}
