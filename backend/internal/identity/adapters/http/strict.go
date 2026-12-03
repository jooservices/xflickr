package http

import (
	"context"
	"errors"

	"github.com/jooservices/xflickr/internal/platform/api/gen"
)

// StrictHandler lets identity tests construct the generated server. API key
// methods are implemented by the accounts module and composed in the API role.
type StrictHandler struct {
	Handler
}

func (StrictHandler) GetReadiness(context.Context, gen.GetReadinessRequestObject) (gen.GetReadinessResponseObject, error) {
	return gen.GetReadiness503JSONResponse{
		Status: gen.ReadinessStatus("error"),
		Dependencies: []gen.DependencyStatus{{
			Name:   "platform.startup",
			Status: gen.DependencyStatusStatus("error"),
		}},
	}, nil
}

var errAPIKeysServedByAccounts = errors.New("identity: api keys are served by the accounts module")

func (StrictHandler) ListKeys(context.Context, gen.ListKeysRequestObject) (gen.ListKeysResponseObject, error) {
	return nil, errAPIKeysServedByAccounts
}

func (StrictHandler) CreateKey(context.Context, gen.CreateKeyRequestObject) (gen.CreateKeyResponseObject, error) {
	return nil, errAPIKeysServedByAccounts
}

func (StrictHandler) DeleteKey(context.Context, gen.DeleteKeyRequestObject) (gen.DeleteKeyResponseObject, error) {
	return nil, errAPIKeysServedByAccounts
}

func (StrictHandler) GetKey(context.Context, gen.GetKeyRequestObject) (gen.GetKeyResponseObject, error) {
	return nil, errAPIKeysServedByAccounts
}

func (StrictHandler) UpdateKey(context.Context, gen.UpdateKeyRequestObject) (gen.UpdateKeyResponseObject, error) {
	return nil, errAPIKeysServedByAccounts
}

var errFlickrAccountsServedByAccounts = errors.New("identity: flickr accounts are served by the accounts module")

func (StrictHandler) ListFlickrAccounts(context.Context, gen.ListFlickrAccountsRequestObject) (gen.ListFlickrAccountsResponseObject, error) {
	return nil, errFlickrAccountsServedByAccounts
}

func (StrictHandler) ConnectFlickrAccount(context.Context, gen.ConnectFlickrAccountRequestObject) (gen.ConnectFlickrAccountResponseObject, error) {
	return nil, errFlickrAccountsServedByAccounts
}

func (StrictHandler) FlickrAccountCallback(context.Context, gen.FlickrAccountCallbackRequestObject) (gen.FlickrAccountCallbackResponseObject, error) {
	return nil, errFlickrAccountsServedByAccounts
}

var errPlansServedBySchedule = errors.New("identity: plans are served by the schedule module")

func (StrictHandler) GetAdminPlans(context.Context, gen.GetAdminPlansRequestObject) (gen.GetAdminPlansResponseObject, error) {
	return nil, errPlansServedBySchedule
}

func (StrictHandler) UpdateAdminPlans(context.Context, gen.UpdateAdminPlansRequestObject) (gen.UpdateAdminPlansResponseObject, error) {
	return nil, errPlansServedBySchedule
}

func (StrictHandler) UpdateAdminUserPlan(context.Context, gen.UpdateAdminUserPlanRequestObject) (gen.UpdateAdminUserPlanResponseObject, error) {
	return nil, errPlansServedBySchedule
}

func (StrictHandler) GetMeCrawlQueue(context.Context, gen.GetMeCrawlQueueRequestObject) (gen.GetMeCrawlQueueResponseObject, error) {
	return nil, errPlansServedBySchedule
}

func (StrictHandler) GetAdminQueue(context.Context, gen.GetAdminQueueRequestObject) (gen.GetAdminQueueResponseObject, error) {
	return nil, errPlansServedBySchedule
}

var errCrawlServedByCrawl = errors.New("identity: crawl controls are served by the crawl module")

func (StrictHandler) GetMeCrawlSettings(context.Context, gen.GetMeCrawlSettingsRequestObject) (gen.GetMeCrawlSettingsResponseObject, error) {
	return nil, errCrawlServedByCrawl
}

func (StrictHandler) UpdateMeCrawlSettings(context.Context, gen.UpdateMeCrawlSettingsRequestObject) (gen.UpdateMeCrawlSettingsResponseObject, error) {
	return nil, errCrawlServedByCrawl
}

func (StrictHandler) GetMeCrawl(context.Context, gen.GetMeCrawlRequestObject) (gen.GetMeCrawlResponseObject, error) {
	return nil, errCrawlServedByCrawl
}

func (StrictHandler) StarMyContact(context.Context, gen.StarMyContactRequestObject) (gen.StarMyContactResponseObject, error) {
	return nil, errCrawlServedByCrawl
}

func (StrictHandler) SelectMyContact(context.Context, gen.SelectMyContactRequestObject) (gen.SelectMyContactResponseObject, error) {
	return nil, errCrawlServedByCrawl
}

func (StrictHandler) PauseCrawlContact(context.Context, gen.PauseCrawlContactRequestObject) (gen.PauseCrawlContactResponseObject, error) {
	return nil, errCrawlServedByCrawl
}

func (StrictHandler) ResumeCrawlContact(context.Context, gen.ResumeCrawlContactRequestObject) (gen.ResumeCrawlContactResponseObject, error) {
	return nil, errCrawlServedByCrawl
}

var errQuotaServedByQuota = errors.New("identity: quota state is served by the quota module")

var errSharingServedBySharing = errors.New("identity: sharing settings are served by the sharing module")

var errCatalogServedByCatalog = errors.New("identity: catalog reads are served by the catalog module")

func (StrictHandler) ListPeople(context.Context, gen.ListPeopleRequestObject) (gen.ListPeopleResponseObject, error) {
	return nil, errCatalogServedByCatalog
}

func (StrictHandler) ListContacts(context.Context, gen.ListContactsRequestObject) (gen.ListContactsResponseObject, error) {
	return nil, errCatalogServedByCatalog
}

func (StrictHandler) GetPerson(context.Context, gen.GetPersonRequestObject) (gen.GetPersonResponseObject, error) {
	return nil, errCatalogServedByCatalog
}

func (StrictHandler) ListPersonPhotos(context.Context, gen.ListPersonPhotosRequestObject) (gen.ListPersonPhotosResponseObject, error) {
	return nil, errCatalogServedByCatalog
}

func (StrictHandler) ListFavorites(context.Context, gen.ListFavoritesRequestObject) (gen.ListFavoritesResponseObject, error) {
	return nil, errCatalogServedByCatalog
}

func (StrictHandler) ListAlbums(context.Context, gen.ListAlbumsRequestObject) (gen.ListAlbumsResponseObject, error) {
	return nil, errCatalogServedByCatalog
}

func (StrictHandler) ListAlbumPhotos(context.Context, gen.ListAlbumPhotosRequestObject) (gen.ListAlbumPhotosResponseObject, error) {
	return nil, errCatalogServedByCatalog
}

func (StrictHandler) GetPhoto(context.Context, gen.GetPhotoRequestObject) (gen.GetPhotoResponseObject, error) {
	return nil, errCatalogServedByCatalog
}

var errDownloadsServedByMedia = errors.New("identity: downloads are served by the media module")

var errEventsServedByPlatform = errors.New("identity: events are served by the platform SSE adapter")

func (StrictHandler) CreateDownload(context.Context, gen.CreateDownloadRequestObject) (gen.CreateDownloadResponseObject, error) {
	return nil, errDownloadsServedByMedia
}

func (StrictHandler) GetDownloadParts(context.Context, gen.GetDownloadPartsRequestObject) (gen.GetDownloadPartsResponseObject, error) {
	return nil, errDownloadsServedByMedia
}

func (StrictHandler) MarkDownloadPartFetched(context.Context, gen.MarkDownloadPartFetchedRequestObject) (gen.MarkDownloadPartFetchedResponseObject, error) {
	return nil, errDownloadsServedByMedia
}

func (StrictHandler) RetryFailedDownload(context.Context, gen.RetryFailedDownloadRequestObject) (gen.RetryFailedDownloadResponseObject, error) {
	return nil, errDownloadsServedByMedia
}

func (StrictHandler) StreamEvents(context.Context, gen.StreamEventsRequestObject) (gen.StreamEventsResponseObject, error) {
	return nil, errEventsServedByPlatform
}

func (StrictHandler) PutMeSharing(context.Context, gen.PutMeSharingRequestObject) (gen.PutMeSharingResponseObject, error) {
	return nil, errSharingServedBySharing
}

func (StrictHandler) GetKeyQuota(context.Context, gen.GetKeyQuotaRequestObject) (gen.GetKeyQuotaResponseObject, error) {
	return nil, errQuotaServedByQuota
}

func (StrictHandler) GetAdminQuota(context.Context, gen.GetAdminQuotaRequestObject) (gen.GetAdminQuotaResponseObject, error) {
	return nil, errQuotaServedByQuota
}

func (StrictHandler) UpdateAdminUsableQuota(context.Context, gen.UpdateAdminUsableQuotaRequestObject) (gen.UpdateAdminUsableQuotaResponseObject, error) {
	return nil, errQuotaServedByQuota
}

func (StrictHandler) UpdateAdminKeyQuota(context.Context, gen.UpdateAdminKeyQuotaRequestObject) (gen.UpdateAdminKeyQuotaResponseObject, error) {
	return nil, errQuotaServedByQuota
}

func (StrictHandler) GetAdminCallStats(context.Context, gen.GetAdminCallStatsRequestObject) (gen.GetAdminCallStatsResponseObject, error) {
	return nil, errQuotaServedByQuota
}

var errOpsServedByOps = errors.New("identity: ops endpoints are served by the ops module")

var errFeatureFlagsServedBySettings = errors.New("identity: feature flags are served by the settings module")

func (StrictHandler) GetAdminOpsStatus(context.Context, gen.GetAdminOpsStatusRequestObject) (gen.GetAdminOpsStatusResponseObject, error) {
	return nil, errOpsServedByOps
}

func (StrictHandler) GetAdminMetrics(context.Context, gen.GetAdminMetricsRequestObject) (gen.GetAdminMetricsResponseObject, error) {
	return nil, errOpsServedByOps
}

func (StrictHandler) ListAdminOpenIncidents(
	context.Context,
	gen.ListAdminOpenIncidentsRequestObject,
) (gen.ListAdminOpenIncidentsResponseObject, error) {
	return nil, errOpsServedByOps
}

func (StrictHandler) GetAdminFlags(context.Context, gen.GetAdminFlagsRequestObject) (gen.GetAdminFlagsResponseObject, error) {
	return nil, errFeatureFlagsServedBySettings
}

func (StrictHandler) GetAdminFlag(context.Context, gen.GetAdminFlagRequestObject) (gen.GetAdminFlagResponseObject, error) {
	return nil, errFeatureFlagsServedBySettings
}

func (StrictHandler) UpdateAdminFlags(context.Context, gen.UpdateAdminFlagsRequestObject) (gen.UpdateAdminFlagsResponseObject, error) {
	return nil, errFeatureFlagsServedBySettings
}

var errNodesServedByCluster = errors.New("identity: node registry endpoints are served by the cluster module")

func (StrictHandler) CreateAdminNode(context.Context, gen.CreateAdminNodeRequestObject) (gen.CreateAdminNodeResponseObject, error) {
	return nil, errNodesServedByCluster
}

func (StrictHandler) HeartbeatNode(context.Context, gen.HeartbeatNodeRequestObject) (gen.HeartbeatNodeResponseObject, error) {
	return nil, errNodesServedByCluster
}
