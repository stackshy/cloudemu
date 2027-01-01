// Package gcproles is the static catalog of GCP predefined IAM roles and the
// permissions they include. It backs roles.get / roles.list on predefined
// roles, roles.queryGrantableRoles, permissions.queryTestablePermissions and
// the permission validation of custom role create and patch.
//
// The catalog holds the commonly used roles with a representative permission
// list per role, not Google's full set of several thousand permissions.
//
// It also lists the OAuth 2.0 scopes an access token can be requested with.
package gcproles

import (
	"regexp"
	"sort"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Prefix is the resource-name prefix of every predefined role.
const Prefix = "roles/"

// Stage values of a role or permission.
const (
	StageGA   = "GA"
	StageBeta = "BETA"
)

// permissionShape is the {service}.{resource}.{verb} form of a permission.
var permissionShape = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*(\.[a-zA-Z][a-zA-Z0-9]*){2,}$`)

// Role is one predefined role.
type Role struct {
	Name        string
	Title       string
	Description string
	Stage       string
	Permissions []string
}

// Permission is one testable permission.
type Permission struct {
	Name  string
	Title string
	Stage string
}

// Lookup returns the predefined role named name ("roles/viewer").
func Lookup(name string) (Role, bool) {
	r, ok := roleTable()[name]
	return r, ok
}

// Find is Lookup with the error roles.get answers.
func Find(name string) (Role, error) {
	r, ok := Lookup(name)
	if !ok {
		return r, cerrors.New(cerrors.NotFound, "The role named "+name+" was not found.")
	}

	return r, nil
}

// Roles returns every predefined role sorted by name.
func Roles() []Role {
	t := roleTable()
	out := make([]Role, 0, len(t))

	for _, r := range t {
		out = append(out, r)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// Permissions returns the union of every predefined role's permissions,
// sorted, as testable permissions.
func Permissions() []Permission {
	names := permissionSet()
	out := make([]Permission, 0, len(names))

	for n := range names {
		out = append(out, Permission{Name: n, Title: n, Stage: StageGA})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// Valid reports whether p is a permission a custom role may include. A
// permission is accepted when a predefined role carries it, or when it has the
// {service}.{resource}.{verb} shape of a known Google Cloud service.
func Valid(p string) bool {
	if permissionSet()[p] {
		return true
	}

	if !permissionShape.MatchString(p) {
		return false
	}

	service, _, _ := strings.Cut(p, ".")

	return knownServices()[service]
}

// Held returns the permissions the predefined role name grants, or nil when
// name is not a predefined role.
func Held(name string) []string {
	r, ok := Lookup(name)
	if !ok {
		return nil
	}

	return r.Permissions
}

var (
	roleTable     = sync.OnceValue(buildRoles)    //nolint:gochecknoglobals // immutable catalog, built once
	permissionSet = sync.OnceValue(buildPerms)    //nolint:gochecknoglobals // immutable catalog, built once
	knownServices = sync.OnceValue(buildServices) //nolint:gochecknoglobals // immutable catalog, built once
)

func buildPerms() map[string]bool {
	out := map[string]bool{}

	for _, r := range roleTable() {
		for _, p := range r.Permissions {
			out[p] = true
		}
	}

	return out
}

func buildServices() map[string]bool {
	out := map[string]bool{}

	for _, s := range strings.Fields(serviceNames) {
		out[s] = true
	}

	return out
}

// googleScopePrefix starts the name of most Google OAuth 2.0 scopes.
const googleScopePrefix = "https://www.googleapis.com/auth/"

// googleScopeNames are the scopes under googleScopePrefix that Google's API
// discovery documents, client libraries, gcloud, the published scope list
// (developers.google.com/identity/protocols/oauth2/scopes) and the guides of
// single products name. The published list does not cover every product.
const googleScopeNames = `accounts.reauth activity adexchange.buyer adexchange.seller adexchange.seller.readonly
admanager admanager.readonly admin.chrome.printers
admin.chrome.printers.readonly admin.contact.delegation admin.contact.delegation.readonly admin.datatransfer
admin.datatransfer.readonly admin.directory.customer
admin.directory.customer.readonly admin.directory.device.chromeos admin.directory.device.chromeos.readonly
admin.directory.device.mobile admin.directory.device.mobile.action admin.directory.device.mobile.readonly
admin.directory.domain admin.directory.domain.readonly admin.directory.group admin.directory.group.member
admin.directory.group.member.readonly admin.directory.group.readonly admin.directory.notifications
admin.directory.orgunit admin.directory.orgunit.readonly admin.directory.resource.calendar
admin.directory.resource.calendar.readonly admin.directory.rolemanagement admin.directory.rolemanagement.readonly
admin.directory.user admin.directory.user.alias admin.directory.user.alias.readonly admin.directory.user.readonly
admin.directory.user.security admin.directory.userschema admin.directory.userschema.readonly
admin.reports.audit.readonly admin.reports.usage.readonly admob.readonly admob.report adsdatahub adsense
adsense.readonly
adsensehost adwords agencies-and-brands agentregistry.read-only agentregistry.read-write aiplatform alloydb.login
analytics analytics.edit
analytics.manage.users analytics.manage.users.readonly analytics.provision analytics.readonly analytics.user.deletion
androidenterprise androidmanagement androidpublisher androidworkprovisioning androidworkzerotouchemm apigateway
apigateway.readonly apihub.readonly apihub.readwrite
apikeys apikeys.readonly appengine.admin appengine.apis apps.alerts apps.groups.migration apps.groups.settings
apps.licensing apps.order apps.order.readonly apps.reports.usage.readonly appsmarketplace.license appstate
apptopology.read-only apptopology.read-write assistant-sdk-prototype assuredworkloads assuredworkloads.readonly
authorized-buyers-marketplace
bigquery bigquery.insertdata bigquery.readonly bigquerymigration bigquerymigration.readonly bigtable.admin
bigtable.admin.cluster
bigtable.admin.instance bigtable.admin.table bigtable.data bigtable.data.readonly bigtable.readonly blogger
blogger.readonly books business.manage calendar calendar.acls calendar.acls.readonly
calendar.addons.current.event.read calendar.addons.current.event.write calendar.addons.execute calendar.app.created
calendar.calendarlist calendar.calendarlist.readonly calendar.calendars calendar.calendars.readonly calendar.events
calendar.events.freebusy calendar.events.owned calendar.events.owned.readonly calendar.events.public.readonly
calendar.events.readonly calendar.freebusy calendar.readonly calendar.settings calendar.settings.readonly ces
chat.admin.delete
chat.admin.memberships chat.admin.memberships.readonly chat.admin.spaces chat.admin.spaces.readonly
chat.app.all.memberships.readonly chat.app.all.messages.readonly chat.app.all.spaces.readonly
chat.app.all.users.readstate.readonly chat.app.delete chat.app.memberships chat.app.memberships.readonly
chat.app.messages.readonly chat.app.spaces chat.app.spaces.create chat.app.spaces.readonly chat.bot chat.customemojis
chat.customemojis.readonly chat.delete chat.import chat.memberships chat.memberships.app chat.memberships.readonly
chat.messages chat.messages.create chat.messages.reactions chat.messages.reactions.create
chat.messages.reactions.readonly chat.messages.readonly chat.spaces chat.spaces.create chat.spaces.pins
chat.spaces.pins.readonly chat.spaces.readonly
chat.users.availability chat.users.availability.readonly chat.users.readstate chat.users.readstate.readonly
chat.users.sections chat.users.sections.readonly chat.users.spacesettings chrome.management.appdetails.readonly
chrome.management.browsers chrome.management.browsers.readonly chrome.management.enrollmenttokens
chrome.management.enrollmenttokens.readonly chrome.management.policy chrome.management.policy.readonly
chrome.management.profiles
chrome.management.profiles.readonly chrome.management.reports.readonly chrome.management.securityinsights
chrome.management.securityinsights.readonly chrome.management.telemetry.readonly chromewebstore
chromewebstore.readonly chronicle chronicle-backstory classroom.addons.student classroom.addons.teacher
classroom.announcements
classroom.announcements.readonly classroom.courses classroom.courses.readonly classroom.coursework.me
classroom.coursework.me.readonly classroom.coursework.students classroom.coursework.students.readonly
classroom.courseworkmaterials classroom.courseworkmaterials.readonly classroom.guardianlinks.me.readonly
classroom.guardianlinks.students classroom.guardianlinks.students.readonly classroom.profile.emails
classroom.profile.photos classroom.push-notifications classroom.rosters classroom.rosters.readonly
classroom.student-submissions.me.readonly classroom.student-submissions.students.readonly classroom.topics
classroom.topics.readonly cloud-auditmanager cloud-backupdr cloud-bigtable.admin cloud-bigtable.admin.cluster
cloud-bigtable.admin.table cloud-bigtable.data cloud-bigtable.data.readonly cloud-billing cloud-billing.readonly
cloud-healthcare cloud-identity.allowlisteddomains cloud-identity.allowlisteddomains.readonly cloud-identity.devices
cloud-identity.devices.lookup cloud-identity.devices.readonly cloud-identity.groups cloud-identity.groups.readonly
cloud-identity.inboundsso cloud-identity.inboundsso.readonly cloud-identity.orgunits cloud-identity.orgunits.readonly
cloud-identity.policies cloud-identity.policies.readonly cloud-language cloud-netapp cloud-platform
cloud-platform.read-only cloud-policytroubleshooter.readonly cloud-translation cloud-vision
cloud.useraccounts.readonly cloud_debugger cloud_search cloud_search.debug cloud_search.indexing cloud_search.query
cloud_search.settings cloud_search.settings.indexing cloud_search.settings.query cloud_search.stats
cloud_search.stats.indexing cloudasset cloudcomposer cloudcomposer.readonly cloudiot cloudkms cloudruntimeconfig
cloudsupport
colaboratory colaboratory.readonly compute compute.readonly consumersurveys consumersurveys.readonly contacts
contacts.other.readonly contacts.readonly
container container.read-only content curation-partners datalineage.read-write datalineage.readonly datamanager
datamanager.partnerlink
dataplex.read-write dataplex.readonly dataportability.alerts.subscriptions
dataportability.businessmessaging.conversations dataportability.chrome.autofill
dataportability.chrome.bookmarks dataportability.chrome.dictionary dataportability.chrome.extensions
dataportability.chrome.history dataportability.chrome.reading_list dataportability.chrome.settings
dataportability.discover.follows dataportability.discover.likes dataportability.discover.not_interested
dataportability.fitbit.device_events
dataportability.maps.aliased_places dataportability.maps.commute_routes dataportability.maps.commute_settings
dataportability.maps.ev_profile dataportability.maps.factual_contributions dataportability.maps.offering_contributions
dataportability.maps.photos_videos dataportability.maps.questions_answers dataportability.maps.reviews
dataportability.maps.starred_places dataportability.maps.vehicle_profile dataportability.myactivity.maps
dataportability.myactivity.myadcenter dataportability.myactivity.play dataportability.myactivity.search
dataportability.myactivity.shopping dataportability.myactivity.youtube dataportability.mymaps.maps
dataportability.nest.camera_event dataportability.nest.camera_feature dataportability.nest.camera_video
dataportability.nest.store dataportability.nest.user dataportability.order_reserve.purchases_reservations
dataportability.pixel.device_data dataportability.play.devices dataportability.play.grouping
dataportability.play.installs dataportability.play.library dataportability.play.playpoints
dataportability.play.promotions dataportability.play.purchases dataportability.play.redemptions
dataportability.play.subscriptions dataportability.play.usersettings dataportability.saved.collections
dataportability.search_ugc.comments dataportability.search_ugc.media.reviews_and_stars
dataportability.search_ugc.media.streaming_video_providers dataportability.search_ugc.media.thumbs
dataportability.search_ugc.media.watched dataportability.searchnotifications.settings
dataportability.searchnotifications.subscriptions dataportability.shopping.addresses dataportability.shopping.reviews
dataportability.streetview.imagery dataportability.youtube.channel dataportability.youtube.clips
dataportability.youtube.comments dataportability.youtube.conversations dataportability.youtube.live_chat
dataportability.youtube.music dataportability.youtube.playable dataportability.youtube.posts
dataportability.youtube.private_playlists dataportability.youtube.private_videos
dataportability.youtube.public_playlists dataportability.youtube.public_videos dataportability.youtube.shopping
dataportability.youtube.subscriptions dataportability.youtube.unlisted_playlists
dataportability.youtube.unlisted_videos dataproc dataproc.read-only datastore datastudio datastudio.readonly
ddmconversions
developer-device-platform developer-device-platform.readonly developerconnect.read-only developerconnect.read-write
developerprofiles developerprofiles.award
devprofiles.full_control.firstparty devstorage.full_control devstorage.read_only devstorage.read_write dfareporting
dfatrafficking dialogflow directory.readonly discoveryengine.assist.readwrite discoveryengine.readwrite
discoveryengine.serving.readwrite display-video display-video-mediaplanning display-video-user-management documents
documents.currentonly
documents.readonly doubleclickbidmanager doubleclicksearch drive drive.activity drive.activity.readonly
drive.addons.metadata.readonly
drive.admin.labels drive.admin.labels.readonly drive.appdata drive.appfolder drive.apps.readonly drive.file
drive.install drive.labels
drive.labels.readonly drive.meet.readonly drive.metadata drive.metadata.readonly drive.photos.readonly drive.readonly
drive.scripts earthengine earthengine.readonly ediscovery ediscovery.readonly factchecktools firebase
firebase.database firebase.messaging
firebase.readonly firebase.remoteconfig fitness.activity.read fitness.activity.write fitness.blood_glucose.read
fitness.blood_glucose.write
fitness.blood_pressure.read fitness.blood_pressure.write fitness.body.read fitness.body.write
fitness.body_temperature.read fitness.body_temperature.write fitness.heart_rate.read fitness.heart_rate.write
fitness.location.read fitness.location.write fitness.nutrition.read fitness.nutrition.write
fitness.oxygen_saturation.read fitness.oxygen_saturation.write fitness.reproductive_health.read
fitness.reproductive_health.write fitness.sleep.read fitness.sleep.write forms forms.body forms.body.readonly
forms.currentonly forms.responses.readonly fusiontables fusiontables.readonly games generative-language.retriever
genomics gerritcodereview
glass.location glass.timeline gmail.addons.current.action.compose gmail.addons.current.message.action
gmail.addons.current.message.metadata gmail.addons.current.message.readonly gmail.compose gmail.drafts
gmail.drafts.create gmail.drafts.readonly gmail.insert gmail.labels
gmail.labels.create gmail.labels.readonly gmail.messages gmail.messages.delete gmail.messages.modify
gmail.messages.readonly gmail.metadata gmail.modify gmail.readonly gmail.send gmail.send.self gmail.settings.basic
gmail.settings.filters gmail.settings.filters.readonly gmail.settings.sharing
googlehealth.activity_and_fitness.readonly googlehealth.activity_and_fitness.writeonly googlehealth.ecg.readonly
googlehealth.health_metrics_and_measurements.readonly googlehealth.health_metrics_and_measurements.writeonly
googlehealth.irn.readonly googlehealth.location.readonly googlehealth.location.writeonly
googlehealth.logged_symptoms.readonly googlehealth.logged_symptoms.writeonly googlehealth.mindfulness.readonly
googlehealth.mindfulness.writeonly googlehealth.nutrition.writeonly
googlehealth.profile.readonly googlehealth.profile.writeonly googlehealth.reproductive_health.readonly
googlehealth.reproductive_health.writeonly
googlehealth.settings.readonly googlehealth.settings.writeonly googlehealth.sleep.readonly
googlehealth.sleep.writeonly groups homegraph iam identitytoolkit indexing jobs keep keep.readonly logging.admin
logging.read logging.write malachite-ingestion manufacturercenter maps-platform.addressvalidation
maps-platform.destinations maps-platform.geocode maps-platform.geocode.address maps-platform.geocode.location
maps-platform.geocode.place maps-platform.places
maps-platform.places.autocomplete maps-platform.places.details maps-platform.places.getphotomedia
maps-platform.places.nearbysearch maps-platform.places.textsearch marketingplatformadmin.analytics.read
marketingplatformadmin.analytics.update meetings.space.created meetings.space.readonly meetings.space.settings
memorystore.read-only memorystore.read-write monitoring monitoring.read monitoring.write ndev.clouddns.readonly
ndev.clouddns.readwrite ndev.cloudman ndev.cloudman.readonly notebooks notebooks.readonly organizationpolicy
organizationpolicy.readonly photoslibrary photoslibrary.appendonly photoslibrary.edit.appcreateddata
photoslibrary.readonly photoslibrary.readonly.appcreateddata photoslibrary.sharing photospicker.mediaitems.readonly
playdeveloperreporting playintegrity playmovies_partner.readonly plus plus.business.manage plus.circles.read
plus.login plus.me plus.media.upload plus.profiles.read plus.stream.read policyassist postmaster postmaster.domain
postmaster.readonly postmaster.traffic.readonly postmaster.user prediction presentations presentations.currentonly
presentations.readonly profile.agerange.read profile.emails.read profile.language.read projecthosting
pubsub rcsbusinessmessaging realtime-bidding redis.read-only redis.read-write replicapool replicapool.readonly run
run.readonly
saasservicemgmt.read-write saasservicemgmt.readonly sasportal script.container.ui script.deployments
script.deployments.readonly script.external_request script.locale
script.metrics script.processes script.projects script.projects.readonly script.scriptapp script.send_mail sdm.service
securesourcemanager.read-write
securitycenter service.management service.management.readonly servicecontrol servicehealth servicehealth.readonly
siteverification siteverification.verify_only source.full_control source.read_only source.read_write
spanner.admin spanner.data spreadsheets spreadsheets.currentonly spreadsheets.readonly sqlservice sqlservice.admin
sqlservice.login
streetviewpublish subscribewithgoogle.publications.entitlements.manage
subscribewithgoogle.publications.entitlements.readonly surveys surveys.readonly tables tagmanager.delete.containers
tagmanager.edit.containers tagmanager.edit.containerversions tagmanager.manage.accounts tagmanager.manage.users
tagmanager.publish tagmanager.readonly taskqueue taskqueue.consumer tasks tasks.readonly trace.append trace.readonly
urlshortener user.addresses.read user.birthday.read user.emails.read user.gender.read user.organization.read
user.phonenumbers.read userinfo.email userinfo.profile userlocation.beacon.registry vectorsearch vectorsearch.readonly
verifiedaccess wallet_object.issuer webcontentpublisher.publications.entitlements.readonly.system
webcontentpublisher.publications.manage.system webmasters webmasters.readonly workspace.linkcreate
workspace.linkpreview youtube
youtube.channel-memberships.creator
youtube.force-ssl youtube.readonly youtube.upload youtubepartner youtubepartner-channel-audit
yt-analytics-monetary.readonly yt-analytics.readonly`

// otherScopes are the OpenID Connect scopes and the older scopes that are not
// under googleScopePrefix.
const otherScopes = `openid email profile https://mail.google.com/
https://www.google.com/m8/feeds https://www.google.com/m8/feeds/
https://www.google.com/calendar/feeds https://www.google.com/calendar/feeds/
https://docs.google.com/feeds https://docs.google.com/feeds/
https://spreadsheets.google.com/feeds https://spreadsheets.google.com/feeds/`

//nolint:gochecknoglobals // immutable, built once from the constants above
var scopeSet = sync.OnceValue(func() map[string]bool {
	out := map[string]bool{}

	for _, s := range strings.Fields(googleScopeNames) {
		out[googleScopePrefix+s] = true
	}

	for _, s := range strings.Fields(otherScopes) {
		out[s] = true
	}

	return out
})

// ValidScope reports whether scope is an OAuth 2.0 scope Google defines.
func ValidScope(scope string) bool {
	return scopeSet()[scope]
}
