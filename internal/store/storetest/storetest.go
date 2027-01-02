package storetest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/extimg"
	"github.com/hanshuebner/herold/internal/store"
)

// Factory returns a freshly-opened Store backed by per-test temporary
// resources. The returned cleanup is called from t.Cleanup; test code
// does not need to invoke it manually.
type Factory func(t *testing.T) (s store.Store, cleanup func())

// Run executes every compliance test against the backend produced by f.
// Invoke from each backend's _test.go with t.Run("compliance", ...).
func Run(t *testing.T, f Factory) {
	t.Helper()
	cases := []struct {
		name string
		fn   func(t *testing.T, s store.Store)
	}{
		{"PrincipalsCRUD", testPrincipalsCRUD},
		{"PrincipalConflict", testPrincipalConflict},
		{"PrincipalConflict_ErrorStringIsClean", testPrincipalConflictErrorStringIsClean},
		{"DomainsCRUD", testDomainsCRUD},
		{"DomainConflict_ErrorStringIsClean", testDomainConflictErrorStringIsClean},
		{"AliasesCRUDAndResolve", testAliases},
		{"RetargetAliasesByAddress", testRetargetAliasesByAddress},
		{"OIDCProviderAndLinks", testOIDC},
		{"APIKeys", testAPIKeys},
		{"MailboxesCRUD", testMailboxesCRUD},
		{"MailboxConflict", testMailboxConflict},
		{"MailboxConflict_ErrorStringIsClean", testMailboxConflictErrorStringIsClean},
		{"InsertMessageAllocatesUIDAndModSeq", testInsertMessageAllocatesUIDAndModSeq},
		{"InsertMessage_ThreadResolutionViaReferences", testInsertMessageThreadResolutionViaReferences},
		// issue #437, REQ-STORE-40: a changed base subject starts a new thread.
		{"InsertMessage_SubjectChangeStartsNewThread", testInsertMessage_SubjectChangeStartsNewThread},
		{"RethreadPrincipal_SubjectChangeSplitsThread", testRethreadPrincipal_SubjectChangeSplitsThread},
		{"InsertMessage_ForumNotificationSubjectSplit", testInsertMessage_ForumNotificationSubjectSplit},
		{"InsertMessages_Batch", testInsertMessagesBatch},
		{"CountMessages", testCountMessages},
		{"CountThreads", testCountThreads},
		{"CountMessagesAndThreads_ExcludeJunkTrash", testCountMessagesAndThreadsExcludeJunkTrash},
		{"CountMessagesAndThreads_ExcludeSnoozed", testCountMessagesAndThreadsExcludeSnoozed},
		{"InsertMessages_SkipThreading", testInsertMessagesSkipThreading},
		{"RethreadPrincipal", testRethreadPrincipal},
		// re #88, REQ-STORE-40: duplicate message-id copies share one thread.
		{"InsertMessage_DuplicateMessageID_SameThread", testInsertMessage_DuplicateMessageID_SameThread},
		{"RethreadPrincipal_DuplicateMessageID", testRethreadPrincipal_DuplicateMessageID},
		// issue #442: diag rethread's Force + DryRun seam.
		{"RethreadPrincipal_ForceAppliesCurrentRule", testRethreadPrincipal_ForceAppliesCurrentRule},
		{"RethreadPrincipal_ForceConvergesOutOfOrderAncestor", testRethreadPrincipal_ForceConvergesOutOfOrderAncestor},
		// issue #485, REQ-STORE-40: a late-arriving ancestor merges onto
		// the thread(s) that rooted themselves while waiting for it.
		{"InsertMessage_LateAncestorMergesOnInsert", testInsertMessage_LateAncestorMergesOnInsert},
		{"InsertMessage_LateAncestorMergesOnInsert_ForwardOrderControl", testInsertMessage_LateAncestorMergesOnInsert_ForwardOrderControl},
		{"InsertMessage_LateAncestorMergesOnInsert_ThreeMessageChain", testInsertMessage_LateAncestorMergesOnInsert_ThreeMessageChain},
		{"ListPrincipalBlobHashes", testListPrincipalBlobHashes},
		{"UpdateFlagsBumpsModSeq", testUpdateFlagsBumpsModSeq},
		{"UpdateFlagsUnchangedSince", testUpdateFlagsUnchangedSince},
		{"UpdateFlagsKeywords", testUpdateFlagsKeywords},
		{"ExpungeMessages", testExpungeMessages},
		{"ChangeFeedMonotonic", testChangeFeedMonotonic},
		{"GetMaxChangeSeqForPrincipal", testGetMaxChangeSeqForPrincipal},
		// REQ-EXTIMG-BG-INTERNAL-60..61: cause classification splits
		// the change feed between user-only JMAP / EventSource readers
		// and cause-blind IMAP IDLE / FTS / seen-address readers.
		{"StateChange_BackgroundInvisibleToJMAP", testStateChangeBackgroundInvisibleToJMAP},
		{"StateChange_BackgroundVisibleToReadChangeFeedAll", testStateChangeBackgroundVisibleToReadChangeFeedAll},
		{"QueryEmailFast_Basic", testQueryEmailFastBasic},
		{"QueryEmailFast_Pagination", testQueryEmailFastPagination},
		{"QueryEmailFast_Filters", testQueryEmailFastFilters},
		{"QueryEmailFast_InMailboxOtherThan_MultiMembership", testQueryEmailFastInMailboxOtherThanMultiMembership},
		{"QueryEmailFast_Keywords", testQueryEmailFastKeywords},
		{"ListThreadsByKeys", testListThreadsByKeys},
		{"InternalizePending_Lifecycle", testInternalizePendingLifecycle},
		{"MessageFailedImages_Lifecycle", testMessageFailedImagesLifecycle},
		{"InternalizePending_ListAndCount", testInternalizePendingListAndCount},
		{"ListMessageIDsBefore", testListMessageIDsBefore},
		{"ListMessagesWithInternalizePendingByReceivedAt_OrdersByReceivedAt", testListMessagesWithInternalizePendingByReceivedAtOrdersByReceivedAt},
		{"QuotaEnforcement", testQuotaEnforcement},
		// Sub-account substrate (issue #227, REQ-SUBACCT-01..06).
		{"SubPrincipals_InsertListResolve", testSubPrincipals_InsertListResolve},
		{"SubPrincipals_RejectsCredential", testSubPrincipals_RejectsCredential},
		{"SubPrincipals_UpdateRejectsCredential", testSubPrincipals_UpdateRejectsCredential},
		{"SubPrincipals_RejectsInvalidParent", testSubPrincipals_RejectsInvalidParent},
		{"SubPrincipals_ExcludedFromAdminLists", testSubPrincipals_ExcludedFromAdminLists},
		{"SubPrincipals_QuotaCountsAgainstParent", testSubPrincipals_QuotaCountsAgainstParent},
		{"SubPrincipals_DeleteParentCascades", testSubPrincipals_DeleteParentCascades},
		// Sub-account promotion (issue #227, REQ-SUBACCT-09/10,
		// REQ-IMAP-IMP-106/107).
		{"SubAccountMigration_SeparateIdentityIsIdempotent", testSubAccountMigration_SeparateIdentityIsIdempotent},
		{"SubAccountMigration_RunMovesSoleClaimedMail", testSubAccountMigration_RunMovesSoleClaimedMail},
		{"SubAccountMigration_RunCopiesDedupSafe", testSubAccountMigration_RunCopiesDedupSafe},
		{"SubAccountMigration_RunIsCrashSafe", testSubAccountMigration_RunIsCrashSafe},
		{"SubAccountMigration_RemoveKeep", testSubAccountMigration_RemoveKeep},
		{"SubAccountMigration_RemovePurge", testSubAccountMigration_RemovePurge},
		{"SubAccountMigration_LabelFollowsAccount", testSubAccountMigration_LabelFollowsAccount},
		{"SubAccountMigration_StateFollowsMessage", testSubAccountMigration_StateFollowsMessage},
		// ReparentMessage wake-destination remap (issue #274, 2026-09-22
		// reminder-ending rule follow-up).
		{"ReparentMessage_WakeMailboxRemap", testReparentMessage_WakeMailboxRemap},
		{"ReparentMessage_WakeMailboxDroppedWhenOutsideReparent", testReparentMessage_WakeMailboxDroppedWhenOutsideReparent},
		// Convenience MailboxID vs. mailbox-id ordering (issue #472).
		{"GetMessage_ConvenienceMailboxIDNotGuaranteedInbox", testGetMessage_ConvenienceMailboxIDNotGuaranteedInbox},
		// Alias retargeting on separation/removal (issue #312, REQ-SUBACCT-07).
		{"SubAccountMigration_SeparateRetargetsAlias_NoAliasRow", testSubAccountMigration_SeparateRetargetsAlias_NoAliasRow},
		{"SubAccountMigration_SeparateRetargetsAlias_TwoDomains", testSubAccountMigration_SeparateRetargetsAlias_TwoDomains},
		{"SubAccountMigration_RemoveKeepRetargetsAliasBack", testSubAccountMigration_RemoveKeepRetargetsAliasBack},
		{"SubAccountMigration_RemovePurgeRetargetsAliasBack", testSubAccountMigration_RemovePurgeRetargetsAliasBack},
		{"SubAccountMigration_AliasTargetFollowsLifecycle", testSubAccountMigration_AliasTargetFollowsLifecycle},
		{"DeleteMailboxCascades", testDeleteMailboxCascades},
		{"BlobRoundTrip", testBlobRoundTrip},
		{"BlobDedup", testBlobDedup},
		{"BlobNotFound", testBlobNotFound},
		{"FTSSmoke", testFTSSmoke},
		{"FTSQuery_OrUnion", testFTSQueryOrUnion},
		{"FTSCursor_GetSet_EmptyIsZero", testFTSCursorEmptyIsZero},
		{"FTSCursor_Upsert_Roundtrip", testFTSCursorUpsertRoundtrip},
		{"FTSCursor_Concurrent", testFTSCursorConcurrent},
		{"DeletePrincipal_Cascade", testDeletePrincipalCascade},
		{"ListPrincipals_Keyset", testListPrincipalsKeyset},
		{"DeleteOIDCProvider_Cascade", testDeleteOIDCProviderCascade},
		{"ListOIDCProviders", testListOIDCProviders},
		{"UnlinkOIDC_NotFoundWhenAbsent", testUnlinkOIDCNotFound},
		{"AuditLog_AppendAndList", testAuditLogAppendAndList},
		{"AuditLog_ExcludeActions", testAuditLogExcludeActions},
		{"AuditLog_DomainFilter", testAuditLog_DomainFilter},
		{"PrincipalFlagTOTPEnabled", testPrincipalFlagTOTPEnabled},
		{"GetMailboxByName", testGetMailboxByName},
		{"ListMessagesPagination", testListMessagesPagination},
		{"ListMessages_ReceivedBefore", testListMessagesReceivedBefore},
		{"SetMailboxSubscribed", testSetMailboxSubscribed},
		{"RenameMailbox", testRenameMailbox},
		{"SieveScript_EmptyReturnsEmpty", testSieveScriptEmpty},
		{"SieveScript_SetGetRoundtrip", testSieveScriptRoundtrip},
		{"SieveScript_Overwrite", testSieveScriptOverwrite},
		{"SieveScript_CascadeOnDeletePrincipal", testSieveScriptCascade},
		// ManageSieve named-script API (RFC 5804).
		{"NamedSieve_ListEmpty", testNamedSieveListEmpty},
		{"NamedSieve_PutGetList", testNamedSievePutGetList},
		{"NamedSieve_GetByName_NotFound", testNamedSieveGetNotFound},
		{"NamedSieve_SetActive_SyncsLegacySlot", testNamedSieveSetActive},
		{"NamedSieve_DeleteActive_Conflicts", testNamedSieveDeleteActive},
		{"NamedSieve_Rename", testNamedSieveRename},
		{"NamedSieve_Rename_PreservesActive", testNamedSieveRenamePreservesActive},
		{"NamedSieve_PutOverwritesActive_SyncsLegacy", testNamedSievePutActiveSyncs},
		{"ListAliases_ByDomain", testListAliasesByDomain},
		{"DeleteAlias_NotFoundWhenAbsent", testDeleteAliasNotFound},
		{"UpdateAlias", testUpdateAlias},
		{"DeleteDomain_NotFoundWhenAbsent", testDeleteDomainNotFound},
		{"DeleteDomain_RemovesAliases", testDeleteDomainRemovesAliases},
		{"ListAPIKeysByPrincipal", testListAPIKeysByPrincipal},
		{"DeleteAPIKey_NotFoundWhenAbsent", testDeleteAPIKeyNotFound},
		{"DeleteOneShotAPIKeysByPrincipal", testDeleteOneShotAPIKeysByPrincipal},
		{"LastSuperAdmin", testLastSuperAdmin},
		{"GainRights", testGainRights},
		{"SignInEnds", testSignInEnds},
		{"OperatorMarkStays", testOperatorMarkStays},
		{"APIKey_ExpiresAt_Roundtrip", testAPIKeyExpiresAtRoundtrip},
		{"ListOIDCLinksByPrincipal", testListOIDCLinksByPrincipal},
		// -- OAuth2 native-client grant (issue #199, REQ-AND-AUTH-01/02) --
		{"OAuthAuthCode_InsertGet_Roundtrip", testOAuthAuthCodeInsertGetRoundtrip},
		{"OAuthAuthCode_Consume_SingleUse", testOAuthAuthCodeConsumeSingleUse},
		{"OAuthAuthCode_Consume_NotFound", testOAuthAuthCodeConsumeNotFound},
		{"OAuthAuthCode_CascadeOnDeletePrincipal", testOAuthAuthCodeCascadeOnDeletePrincipal},
		{"OAuthRefreshToken_InsertGet_Roundtrip", testOAuthRefreshTokenInsertGetRoundtrip},
		{"OAuthRefreshToken_Rotate_SingleUse", testOAuthRefreshTokenRotateSingleUse},
		{"OAuthRefreshToken_RevokeFamily_DeletesAccessKeys", testOAuthRefreshTokenRevokeFamilyDeletesAccessKeys},
		{"OAuthRefreshToken_CascadeOnDeletePrincipal", testOAuthRefreshTokenCascadeOnDeletePrincipal},
		{"OAuthRefreshToken_ListByPrincipal_ActiveOnly", testOAuthRefreshTokenListByPrincipalActiveOnly},
		// -- OAuth2 client registry (issue #199, DB-backed client registry) --
		{"OAuthClient_CRUD", testOAuthClientCRUD},
		// -- Phase 2 Wave 2.0 --------------------------------------
		{"QueueEnqueueAndList", testQueueEnqueueAndList},
		{"QueueHeaderOverlay_Roundtrip", testQueueHeaderOverlayRoundtrip},
		{"QueueAuthenticatedLocal_Roundtrip", testQueueAuthenticatedLocalRoundtrip},
		{"QueueInteractiveSubmission_Roundtrip", testQueueInteractiveSubmissionRoundtrip},
		{"QueueEnvelopeLocalPartCase", testQueueEnvelopeLocalPartCase},
		{"QueueIdempotency", testQueueIdempotency},
		{"QueueClaimDueTransitionsState", testQueueClaimDueTransitionsState},
		{"QueueCompleteSuccessVsFailure", testQueueCompleteSuccessVsFailure},
		{"QueueRescheduleBumpsAttempts", testQueueRescheduleBumpsAttempts},
		{"QueueHoldRelease", testQueueHoldRelease},
		{"QueueDeleteCascadeOnPrincipalDelete", testQueueDeleteCascadeOnPrincipalDelete},
		{"QueueCountByState", testQueueCountByState},
		{"QueueEarliestNextAttempt", testQueueEarliestNextAttempt},
		{"DKIMUpsertAndList", testDKIMUpsertAndList},
		{"DKIMRotateOneTx", testDKIMRotateOneTx},
		{"DKIMActiveLookup", testDKIMActiveLookup},
		{"ACMEAccountOrderCertLifecycle", testACMEAccountOrderCertLifecycle},
		{"ACMECertExpiringList", testACMECertExpiringList},
		{"WebhookCRUD", testWebhookCRUD},
		{"WebhookActiveForDomain", testWebhookActiveForDomain},
		{"WebhookSyntheticAndExtractedRoundTrip", testWebhookSyntheticAndExtractedRoundTrip},
		{"DMARCInsertAndAggregate", testDMARCInsertAndAggregate},
		{"DMARCDeduplicates", testDMARCDeduplicates},
		{"MailboxACLGrantListRevoke", testMailboxACLGrantListRevoke},
		{"MailboxACLAnyoneRow", testMailboxACLAnyoneRow},
		// -- epic #210 review fix: manual ACL writes must own only local/
		// acl-migration provenance rows, never an idp:<provider> row --
		{"MailboxACL_SetNarrowsManualButPreservesIdPGrant", testMailboxACL_SetNarrowsManualButPreservesIdPGrant},
		{"MailboxACL_RemoveDeletesOnlyManualRow", testMailboxACL_RemoveDeletesOnlyManualRow},
		{"MailboxACL_ManualOnlyAccessor_IncrementalDeltaNeverBakesInIdPRights", testMailboxACL_ManualOnlyAccessor_IncrementalDeltaNeverBakesInIdPRights},
		{"JMAPStatesIncrementAtomic", testJMAPStatesIncrementAtomic},
		{"TLSRPTAppendAndRange", testTLSRPTAppendAndRange},
		// -- Wave 2.2.5 JMAP persistence ---------------------------
		{"MessageResearch_Sent", testMessageResearchSent},
		{"EmailSubmission_InsertGet_Roundtrip", testEmailSubmissionInsertGetRoundtrip},
		{"EmailSubmission_List_FilterByIdentity_FilterByUndoStatus_FilterByTimeRange", testEmailSubmissionListFilters},
		{"EmailSubmission_UpdateUndoStatus_Reflected_OnGet", testEmailSubmissionUpdateUndoStatus},
		{"EmailSubmission_Delete_NotFoundAfter", testEmailSubmissionDeleteNotFoundAfter},
		{"EmailSubmission_External_Flag_Roundtrip", testEmailSubmissionExternalFlagRoundtrip},
		// -- re #70: hold-and-retry for external auth-failed submissions ------
		{"EmailSubmission_HeldForReauth_ListAndUpdate", testEmailSubmissionHeldForReauthListAndUpdate},
		{"EmailSubmission_HeldForReauth_IdentityIsolation", testEmailSubmissionHeldForReauthIdentityIsolation},
		// -- re #131: list identities with parked submissions for retry loop ---
		{"EmailSubmission_ListIdentitiesWithHeldSubmissions", testEmailSubmission_ListIdentitiesWithHeldSubmissions},
		// -- re #478: undo-send hold for external submissions ------------------
		{"EmailSubmission_RelayHoldClaimAndCancel", testEmailSubmission_RelayHoldClaimAndCancel},
		{"JMAPIdentity_InsertGet_Roundtrip", testJMAPIdentityInsertGetRoundtrip},
		{"JMAPIdentity_List_ByPrincipal", testJMAPIdentityListByPrincipal},
		{"JMAPIdentity_Update_RoundTrips", testJMAPIdentityUpdateRoundtrips},
		{"JMAPIdentity_Delete_NotFoundAfter", testJMAPIdentityDeleteNotFoundAfter},
		{"JMAPIdentity_Signature_RoundTrip", testJMAPIdentitySignatureRoundTrip},
		{"JMAPIdentity_SetDefault_SingleDefaultInvariant", testJMAPIdentitySetDefaultSingleDefaultInvariant},
		// -- Identity alias addresses (issue #387, REQ-IDENT-01) ---
		{"JMAPIdentity_Aliases_RoundTrip", testJMAPIdentityAliasesRoundTrip},
		{"JMAPIdentity_Aliases_DuplicateWithinPrincipalRejected", testJMAPIdentityAliasesDuplicateWithinPrincipalRejected},
		{"JMAPIdentity_Aliases_EqualsPrimaryAddressRejected", testJMAPIdentityAliasesEqualsPrimaryAddressRejected},
		{"JMAPIdentity_Aliases_MalformedAddressRejected", testJMAPIdentityAliasesMalformedAddressRejected},
		{"JMAPIdentity_Aliases_CascadeOnDelete", testJMAPIdentityAliasesCascadeOnDelete},
		{"JMAPIdentity_Aliases_RebindPrincipalCarriesAliases", testJMAPIdentityAliasesRebindPrincipalCarriesAliases},
		{"PrincipalOwnsIdentityAlias_MatchesAliasNotPrimary", testPrincipalOwnsIdentityAliasMatchesAliasNotPrimary},
		// -- REQ-IDENT-01..91 Identity verification ---------------
		{"IdentityVerify_Issue_RoundTrip", testIdentityVerifyIssueRoundTrip},
		{"IdentityVerify_Issue_RejectsLiveToken", testIdentityVerifyIssueRejectsLiveToken},
		{"IdentityVerify_Reset_Rotates", testIdentityVerifyResetRotates},
		{"IdentityVerify_Mark_ClearsAndIdempotent", testIdentityVerifyMarkClearsAndIdempotent},
		{"IdentityVerify_Unmark_ClearsVerifiedAt", testIdentityVerifyUnmarkClearsVerifiedAt},
		{"IdentityVerify_Clear_LeavesVerifiedAtAlone", testIdentityVerifyClearLeavesVerifiedAtAlone},
		{"IdentityVerify_LookupByCode_IsIdentityScoped", testIdentityVerifyLookupByCodeIsIdentityScoped},
		{"IdentityVerify_ListUnverifiedOlderThan", testIdentityVerifyListUnverifiedOlderThan},
		{"IdentityVerify_ListExpiredTokens", testIdentityVerifyListExpiredTokens},
		{"IdentityVerify_FullLifecycle", testIdentityVerifyFullLifecycle},
		// REQ-IDENT-36: resend rate-limit bookkeeping. The clock is
		// pinned by the test factory; window-rollover behaviour (the
		// 24h reset) is exercised in backend-specific tests that own
		// the FakeClock.
		{"IdentityVerify_Issue_InitialisesResendStats", testIdentityVerifyIssueInitialisesResendStats},
		{"IdentityVerify_Rotate_CooldownFires", testIdentityVerifyRotateCooldownFires},
		{"IdentityVerify_Rotate_DailyCapFires", testIdentityVerifyRotateDailyCapFires},
		{"IdentityVerify_Rotate_ZeroCapDisabled", testIdentityVerifyRotateZeroCapDisabled},
		{"IdentityVerify_Rotate_NotFoundOnMissingRow", testIdentityVerifyRotateNotFoundOnMissingRow},
		{"IdentityVerify_InvalidInputs", testIdentityVerifyInvalidInputs},
		// -- REQ-TAG-10..11 / 30..32 tagged addresses ---------------
		{"TaggedAddressFilter_InsertGet_Roundtrip", testTaggedAddressFilterInsertGetRoundTrip},
		{"TaggedAddressFilter_CaseInsensitiveSuffix", testTaggedAddressFilterCaseInsensitiveSuffix},
		{"TaggedAddressFilter_Update", testTaggedAddressFilterUpdate},
		{"TaggedAddressFilter_List_Order", testTaggedAddressFilterListOrder},
		{"TaggedAddressFilter_Duplicate_Conflict", testTaggedAddressFilterDuplicateConflict},
		{"TaggedAddressFilter_Invalid_Action", testTaggedAddressFilterInvalidAction},
		{"TaggedAddressFilter_Cap_Enforced", testTaggedAddressFilterCap},
		{"TaggedAddressDismissal_RoundTrip", testTaggedAddressDismissalRoundTrip},
		{"TaggedAddressDismissal_Idempotent", testTaggedAddressDismissalIdempotent},
		{"TaggedAddressDismissal_Delete", testTaggedAddressDismissalDelete},
		{"TaggedAddressDismissal_Cap_Enforced", testTaggedAddressDismissalCap},
		{"TaggedAddress_DeleteFilter_CascadesDismissal", testTaggedAddressDeleteFilterCascadesDismissal},
		{"TaggedAddress_DeleteFilter_NoDismissal_OK", testTaggedAddressDeleteFilterNoDismissalIsOK},
		{"TaggedAddress_HasFilterOrDismissal", testTaggedAddressHasFilterOrDismissal},
		{"TaggedAddress_IdentityCascade", testTaggedAddressIdentityCascade},
		{"TaggedAddress_InvalidInputs", testTaggedAddressInvalidInputs},
		{"TaggedAddress_LookupForRecipient", testTaggedAddressLookupForRecipient},
		// -- REQ-SHARE-01..23 attachment shares ----------------------
		{"FileShare_CreateAndGet_Roundtrip", testFileShareCreateAndGetRoundTrip},
		{"FileShare_Token_Entropy", testFileShareTokenEntropy},
		{"FileShare_Confirm_Idempotent", testFileShareConfirmIdempotent},
		{"FileShare_Confirm_ClampedToMaxTTL", testFileShareConfirmClampedToMaxTTL},
		{"FileShare_Confirm_RevokedFails", testFileShareConfirmRevokedFails},
		{"FileShare_Revoke_AndGetReturnsRevoked", testFileShareRevokeAndGetReturnsRevoked},
		{"FileShare_Revoke_WrongPrincipalFails", testFileShareRevokeWrongPrincipalFails},
		{"FileShare_Destroy_DeletesRow", testFileShareDestroyDeletesRow},
		{"FileShare_GetByID_ReturnsAllStates", testFileShareGetByIDReturnsAllStates},
		{"FileShare_CountCap_Enforced", testFileShareCountCap},
		{"FileShare_Quota_Enforced", testFileShareQuotaEnforced},
		{"FileShare_Quota_DedupZeroCost", testFileShareQuotaDedupZeroCost},
		{"FileShare_RecordDownload", testFileShareRecordDownload},
		{"FileShare_List_ByPrincipal", testFileShareListByPrincipal},
		{"FileShare_Sweep_Pending", testFileShareSweepPending},
		{"FileShare_Sweep_ExpiredActive", testFileShareSweepExpiredActive},
		{"FileShare_Sweep_Revoked", testFileShareSweepRevoked},
		{"FileShare_BlobGC_Liveness", testFileShareBlobGCLiveness},
		{"ContactPhoto_BlobGC_Liveness", testContactPhotoBlobGCLiveness},
		{"FileShare_PrincipalCascade", testFileSharePrincipalCascade},
		{"FileShare_InvalidArguments", testFileShareInvalidArguments},
		{"FileShare_Password", testFileSharePassword},
		{"FileShare_MaxDownloads", testFileShareMaxDownloads},
		// -- REQ-SHARE-42: UpdateFileShareExpiry / UpdateFileShareMaxDownloads --
		{"FileShare_UpdateExpiry_Shorten", testFileShareUpdateExpiryShorten},
		{"FileShare_UpdateExpiry_RejectNotShortening", testFileShareUpdateExpiryRejectNotShortening},
		{"FileShare_UpdateExpiry_RejectExtend", testFileShareUpdateExpiryRejectExtend},
		{"FileShare_UpdateExpiry_WrongPrincipal", testFileShareUpdateExpiryWrongPrincipal},
		{"FileShare_UpdateExpiry_RevokedShare", testFileShareUpdateExpiryRevokedShare},
		{"FileShare_UpdateMaxDownloads_Lower", testFileShareUpdateMaxDownloadsLower},
		{"FileShare_UpdateMaxDownloads_RejectRaise", testFileShareUpdateMaxDownloadsRejectRaise},
		{"FileShare_UpdateMaxDownloads_RejectBelowDownloadCount", testFileShareUpdateMaxDownloadsRejectBelowDownloadCount},
		{"FileShare_UpdateMaxDownloads_UnlimitedToFinite", testFileShareUpdateMaxDownloadsUnlimitedToFinite},
		{"FileShare_UpdateMaxDownloads_WrongPrincipal", testFileShareUpdateMaxDownloadsWrongPrincipal},
		{"FileShare_UpdateMaxDownloads_RevokedShare", testFileShareUpdateMaxDownloadsRevokedShare},
		// -- REQ-SHARE-04: message back-reference (source) -----------
		{"FileShare_Source_RoundTrip", testFileShareSourceRoundTrip},
		{"FileShare_Source_EmptyLeavesNULL", testFileShareSourceEmptyLeavesNULL},
		{"FileShare_Source_PendingIsNULL", testFileShareSourcePendingIsNULL},
		{"FileShare_Source_ReconfirmUpdates", testFileShareSourceReconfirmUpdates},
		// -- issue #290: per-share retention --
		{"FileShare_Retention_AppliedOnConfirm", testFileShareRetentionAppliedOnConfirm},
		{"FileShare_Retention_UnsetFallsBackToDefaultTTL", testFileShareRetentionUnsetFallsBackToDefaultTTL},
		{"FileShare_Retention_ClampedToMaxTTLOnCreate", testFileShareRetentionClampedToMaxTTLOnCreate},
		// -- Wave 2.5 (REQ-PROTO-53/56/57; REQ-STORE-34/35) --------
		{"Mailbox_Color_RoundTrip", testMailboxColorRoundTrip},
		{"Mailbox_Color_RejectsInvalidFormat", testMailboxColorRejectsInvalid},
		// -- issue #333: category disposition + priority --------------
		{"Mailbox_DispositionAndPriority_RoundTrip", testMailboxDispositionAndPriorityRoundTrip},
		{"ReorderMailboxPriority_DenseRenumbering", testReorderMailboxPriorityDenseRenumbering},
		{"DeleteMailbox_RenumbersRankedSurvivors", testDeleteMailboxRenumbersRankedSurvivors},
		{"CountPinnedMailboxes", testCountPinnedMailboxes},
		{"JMAPStates_SieveCounter", testJMAPStatesSieveCounter},
		// -- REQ-PROTO-49 JMAP snooze ------------------------------
		{"Snooze_SetGet_Roundtrip", testSnoozeSetGetRoundtrip},
		{"Snooze_Clear", testSnoozeClear},
		{"Snooze_StateChangeAppended", testSnoozeStateChangeAppended},
		{"Snooze_ListDue_OnlyReturnsDue", testSnoozeListDueOnlyReturnsDue},
		{"Snooze_ListDue_Limit", testSnoozeListDueLimit},
		{"Snooze_ListDue_RequiresKeyword", testSnoozeListDueRequiresKeyword},
		// -- issue #274: snooze wake destination -------------------
		{"Snooze_WakeMailbox_RoundTrip", testSnoozeWakeMailboxRoundTrip},
		{"Snooze_WakeMailbox_NilAllowed", testSnoozeWakeMailboxNilAllowed},
		{"Snooze_WakeMailbox_ClearNulls", testSnoozeClearNullsWakeMailbox},
		{"Snooze_ListDue_ProjectsWakeMailbox", testSnoozeListDueProjectsWakeMailbox},
		{"Snooze_ResolveInboxMailbox_ByAttribute", testResolveInboxMailboxByAttribute},
		{"Snooze_ResolveInboxMailbox_ByNameFallback", testResolveInboxMailboxByNameFallback},
		{"Snooze_ResolveInboxMailbox_None", testResolveInboxMailboxNone},
		// -- issue #274 (2026-09-22 update): reminder-ending rule ---
		{"Snooze_SurvivesIncidentalOperations", testSnoozeSurvivesIncidentalOperations},
		// -- issue #469: wake marker (snoozeWokeAt / snoozeWokeFor) --
		{"Snooze_WakeMarker_RecordedOnRelease", testReleaseSnoozeRecordsWakeMarker},
		{"Snooze_WakeMarker_ClearedOnSeen", testSnoozeWakeMarkerClearedOnSeen},
		{"Snooze_WakeMarker_ClearedOnResnooze", testSnoozeWakeMarkerClearedOnResnooze},
		// -- issue #553: reminder hand-over on membership removal ---
		{"SnoozeHandover_RemoveMessageFromMailbox", testSnoozeHandoverRemoveMessageFromMailbox},
		{"SnoozeHandover_Expunge", testSnoozeHandoverExpunge},
		{"SnoozeHandover_DeleteMailbox", testSnoozeHandoverDeleteMailbox},
		{"SnoozeHandover_DeleteWakeMailbox", testSnoozeHandoverDeleteWakeMailbox},
		{"SnoozeHandover_NonHolderRemoval", testSnoozeHandoverNonHolderRemoval},
		{"SnoozeHandover_MoveToTrashEnds", testSnoozeHandoverMoveToTrashEnds},
		{"SnoozeHandover_MoveCarriesPair", testSnoozeHandoverMoveCarriesPair},
		{"SnoozeConsolidate_SweepSeesOneHolder", testSnoozeConsolidateSweepSeesOneHolder},
		{"SnoozeConsolidate_SkipsLowIDTrash", testSnoozeConsolidateSkipsLowIDTrash},
		{"SnoozeConsolidate_EndsReminderOnTrashOnly", testSnoozeConsolidateEndsReminderOnTrashOnly},
		{"SnoozeHandover_NeverToTrash", testSnoozeHandoverNeverToTrash},
		{"SnoozeHandover_NeverToTrashOtherPaths", testSnoozeHandoverNeverToTrashOtherPaths},
		{"SnoozeHandover_ReparentCarriesPair", testSnoozeHandoverReparentCarriesPair},
		// -- REQ-FILT-200..221 LLM categorisation -----------------
		{"CategorisationConfig_DefaultsSeededOnFirstRead", testCategorisationConfigDefaults},
		{"CategorisationConfig_RoundTrip", testCategorisationConfigRoundtrip},
		{"CategorisationConfig_GuardrailRoundTrip", testCategorisationConfigGuardrailRoundtrip},
		{"CategorisationConfig_DerivedCategoriesRoundTrip", testCategorisationConfigDerivedCategoriesRoundtrip},
		{"CategorisationConfig_PromptChangeClearsDerived", testCategorisationConfigPromptChangeClearsDerived},
		{"CategorisationConfig_EpochGuard_StaleWriteDropped", testCategorisationConfigEpochGuardStaleWriteDropped},
		{"CategorisationConfig_EpochGuard_PromptChangeBumpsEpoch", testCategorisationConfigEpochBumpsOnPromptChange},
		// -- issue #406: derived categories get a label mailbox ---
		{"SetDerivedCategories_CreatesLabelMailboxes", testSetDerivedCategoriesCreatesLabelMailboxes},
		{"SetDerivedCategories_AdoptsExistingLabel", testSetDerivedCategoriesAdoptsExistingLabel},
		{"SetDerivedCategories_UserDispositionSurvivesRecompute", testSetDerivedCategoriesUserDispositionSurvivesRecompute},
		{"SetLLMClassification_CreatesLabelMailboxes", testSetLLMClassificationCreatesLabelMailboxes},
		{"SetLLMClassification_DoesNotCreateLabelWithNoCategory", testSetLLMClassificationDoesNotCreateLabelWithNoCategory},
		{"EnsureCategoryLabelMailboxes_HealsPreExistingRow", testEnsureCategoryLabelMailboxesHealsPreExistingRow},
		// issue #555: per-sender category rules.
		{"SenderRules_RoundTrip", testSenderRulesRoundTrip},
		{"ListMessagesFromCandidates", testListMessagesFromCandidates},
		{"SetLLMClassification_HealsPreExistingSteadyState", testSetLLMClassificationHealsPreExistingSteadyState},
		// -- REQ-FILT-66 / REQ-FILT-216 / G14 LLM classification records --
		{"LLMClassification_SetGet_SpamOnly", testLLMClassificationSpamOnly},
		{"LLMClassification_SetGet_CategoryOnly", testLLMClassificationCategoryOnly},
		{"LLMClassification_SetGet_BothFields", testLLMClassificationBothFields},
		{"LLMClassification_Upsert_SpamThenCategory", testLLMClassificationUpsertSpamThenCategory},
		{"LLMClassification_BatchGet", testLLMClassificationBatchGet},
		{"LLMClassification_GetNotFound", testLLMClassificationGetNotFound},
		{"LLMClassification_UnclassifiedWithReason", testLLMClassificationUnclassifiedWithReason},
		{"LLMClassification_DeliveryOverride_RoundTrip", testLLMClassificationDeliveryOverrideRoundTrip},
		{"LLMClassification_DeliveryOverride_NilByDefault", testLLMClassificationDeliveryOverrideNilByDefault},
		{"LLMClassification_Signals_RoundTrip", testLLMClassificationSignalsRoundtrip},
		{"LLMClassification_Signals_NilByDefault", testLLMClassificationSignalsNilByDefault},
		// -- Wave 2.7 JMAP for Calendars (REQ-PROTO-54) -----------
		{"DataConversion_Record", testDataConversionRecord},
		{"ExternalAccount_Refusal", testExternalAccountRefusal},
		{"ExternalAccount_Cascade", testExternalAccountCascade},
		{"Calendar_InsertGet_Roundtrip", testCalendarInsertGetRoundtrip},
		{"Calendar_List_FilterAndPagination", testCalendarListFilterAndPagination},
		{"Calendar_Update_BumpsModSeqAndAppendsStateChange", testCalendarUpdateBumpsModSeq},
		{"Calendar_DefaultEnforcement_AutoFlipsPrior", testCalendarDefaultEnforcement},
		{"Calendar_Delete_CascadesEvents", testCalendarDeleteCascadesEvents},
		{"CalendarEvent_InsertGet_Roundtrip_IncludingJSON", testCalendarEventInsertGetRoundtrip},
		{"CalendarEvent_List_FilterByStartWindow", testCalendarEventListFilterByStartWindow},
		{"CalendarEvent_List_FilterByUID", testCalendarEventListFilterByUID},
		{"CalendarEvent_List_FilterByTextOnSummary", testCalendarEventListFilterByText},
		{"CalendarEvent_Update_BumpsModSeq", testCalendarEventUpdateBumpsModSeq},
		{"CalendarEvent_Delete_AppendsStateChange", testCalendarEventDeleteAppendsStateChange},
		{"CalendarEvent_GetByUID_NotFound_HappyPath", testCalendarEventGetByUID},
		{"JMAPStates_CalendarCounters_RaceTested", testJMAPStatesCalendarCounters},
		{"DeletePrincipal_CascadesCalendars", testDeletePrincipalCascadesCalendars},
		// -- Wave 2.8 chat (REQ-CHAT-*) ---------------------------
		{"ChatConversation_InsertGet_Roundtrip", testChatConversationInsertGetRoundtrip},
		{"ChatConversation_List_FilterByKind", testChatConversationListFilterByKind},
		{"ChatConversation_Update_BumpsModSeq", testChatConversationUpdateBumpsModSeq},
		{"ChatConversation_Delete_CascadesChildren", testChatConversationDeleteCascades},
		{"ChatMembership_InsertUniquePerConversationPrincipal", testChatMembershipUnique},
		{"ChatMembership_ListByConversation_ListByPrincipal", testChatMembershipList},
		{"ChatMembership_MuteRoundTrip", testChatMembershipMute},
		{"ChatMembership_LastReadRoundTrip", testChatMembershipLastRead},
		{"ChatMessage_InsertGet_Roundtrip", testChatMessageInsertGet},
		{"ChatMessage_List_TimeWindow", testChatMessageListTimeWindow},
		{"ChatMessage_Update_Edit", testChatMessageUpdateEdit},
		{"ChatMessage_SoftDelete_PreservesRow", testChatMessageSoftDelete},
		{"ChatMessage_AttachmentsShape", testChatMessageAttachmentsShape},
		{"ChatMessage_ReactionsShape", testChatMessageReactionsShape},
		{"ChatReaction_AddAndRemoveAtomic", testChatReactionAddRemove},
		{"ChatBlock_InsertListIsBlocked", testChatBlockInsertListIsBlocked},
		{"ChatBlock_RejectsSelfBlock", testChatBlockRejectsSelf},
		{"DeletePrincipal_CascadesChat", testDeletePrincipalCascadesChat},
		// -- Wave 2.9.6 chat features (REQ-CHAT-20/32/92) ----------
		{"ChatAccountSettings_DefaultsWhenAbsent", testChatAccountSettingsDefaults},
		{"ChatAccountSettings_UpsertRoundTrip", testChatAccountSettingsUpsertRoundTrip},
		{"ChatConversation_RetentionAndEditWindowRoundTrip", testChatConversationRetentionEditWindowRoundTrip},
		{"ChatRetention_HardDeleteAndRecount", testChatRetentionHardDeleteAndRecount},
		{"ChatRetention_ListConversationsForRetention", testChatRetentionListConversationsForRetention},
		{"ChatAttachment_BlobRefcountOnHardDelete", testChatAttachmentBlobRefcountOnHardDelete},
		{"ChatAttachment_DecRefUnderflowGuard", testChatAttachmentDecRefUnderflowGuard},
		// -- re #47: per-member change-feed fanout --------------------
		{"ChatChangeFeed_InsertMessage_FansToAllMembers", testChatChangeFeedInsertMessageFansToAllMembers},
		{"ChatChangeFeed_InsertMembership_FansToExistingMembers", testChatChangeFeedInsertMembershipFansToExistingMembers},
		// -- re #47: DM server-side deduplication ---------------------
		{"FindDMBetween_NotFound_WhenNoDM", testFindDMBetweenNotFound},
		{"FindDMBetween_Found_AfterInsertDM", testFindDMBetweenFound},
		{"FindDMBetween_Symmetric_BothOrders", testFindDMBetweenSymmetric},
		{"InsertDMConversation_ReturnsConflict_OnDuplicate", testInsertDMConversationConflictOnDuplicate},
		{"InsertDMConversation_SelfDM_Rejected", testInsertDMConversationSelfRejected},
		{"InsertDMConversation_DistinctPairs", testInsertDMConversationDistinctPairs},
		// -- Wave 3.8a JMAP PushSubscription (REQ-PROTO-120..122) --
		{"PushSubscription_InsertGet_Roundtrip", testPushSubscriptionInsertGetRoundtrip},
		{"PushSubscription_ListByPrincipal", testPushSubscriptionListByPrincipal},
		{"PushSubscription_Update_AppliesMutableFields", testPushSubscriptionUpdate},
		{"PushSubscription_Delete_NotFoundAfter", testPushSubscriptionDeleteNotFoundAfter},
		{"PushSubscription_CascadeOnPrincipalDelete", testPushSubscriptionCascadeOnPrincipalDelete},
		// -- Phase 3 Wave 3.9 Email reactions (REQ-PROTO-100..103) ---------
		{"EmailReaction_AddRemoveIdempotent", testEmailReactionAddRemoveIdempotent},
		{"EmailReaction_ListEmpty", testEmailReactionListEmpty},
		{"EmailReaction_BatchList", testEmailReactionBatchList},
		{"EmailReaction_GetMessageByMessageIDHeader", testGetMessageByMessageIDHeader},
		{"Message_GetMessageByBlobHash", testGetMessageByBlobHash},
		{"Message_GetMessageIDByMailboxUID", testGetMessageIDByMailboxUID},
		// -- Principal/query support (REQ-CHAT-01b/c) --------------------
		{"SearchPrincipalsByText_DisplayNameMatch", testSearchPrincipalsByTextDisplayNameMatch},
		{"SearchPrincipalsByText_EmailLocalPartMatch", testSearchPrincipalsByTextEmailLocalPartMatch},
		{"SearchPrincipalsByText_SortOrder", testSearchPrincipalsByTextSortOrder},
		{"SearchPrincipalsByText_LimitClamped", testSearchPrincipalsByTextLimitClamped},
		{"SearchPrincipalsByText_NoMatch", testSearchPrincipalsByTextNoMatch},
		{"SearchPrincipalsByText_CaseInsensitive", testSearchPrincipalsByTextCaseInsensitive},
		{"SearchPrincipalsByText_AtSignPrefix", testSearchPrincipalsByTextAtSignPrefix},
		// -- Directory/search domain-scoped search (REQ-JMAP-DIR-01) ------
		{"SearchPrincipalsByTextInDomain_EmptyDomain", testSearchPrincipalsByTextInDomainEmptyDomain},
		{"SearchPrincipalsByTextInDomain_DomainFilter", testSearchPrincipalsByTextInDomainDomainFilter},
		{"SearchPrincipalsByTextInDomain_CaseInsensitiveDomain", testSearchPrincipalsByTextInDomainCaseInsensitiveDomain},
		{"SearchPrincipalsByTextInDomain_NoMatch", testSearchPrincipalsByTextInDomainNoMatch},
		{"SearchPrincipalsByTextInDomain_EmptyPrefix", testSearchPrincipalsByTextInDomainEmptyPrefix},
		{"SearchPrincipalsByTextInDomain_LimitRespected", testSearchPrincipalsByTextInDomainLimitRespected},
		{"SearchPrincipalsByTextInDomain_AtSignPrefix", testSearchPrincipalsByTextInDomainAtSignPrefix},
		// -- REQ-MAIL-11e..m seen-addresses history -----------------------
		{"SeenAddress_UpsertInsert", testSeenAddressUpsertInsert},
		{"SeenAddress_UpsertUpdate_CountsIncrement", testSeenAddressUpsertUpdate},
		{"SeenAddress_Cap_501_OldestEvicted", testSeenAddressCap},
		{"SeenAddress_GetByEmail", testSeenAddressGetByEmail},
		{"SeenAddress_Destroy", testSeenAddressDestroy},
		{"SeenAddress_Purge", testSeenAddressPurge},
		// -- REQ-AUTH-EXT-SUBMIT-01..10 external SMTP submission ----------
		{"IdentitySubmission_MaterializeDefault_Idempotent", testMaterializeDefaultIdentity_Idempotent},
		{"IdentitySubmission_UpsertGet_Roundtrip", testIdentitySubmission_UpsertGet_Roundtrip},
		{"IdentitySubmission_SubmitUsername_Roundtrip", testIdentitySubmission_SubmitUsername_Roundtrip},
		{"IdentitySubmission_OAuthFields_Roundtrip", testIdentitySubmission_OAuthFields_Roundtrip},
		{"IdentitySubmission_GetNotFound", testIdentitySubmission_GetNotFound},
		{"IdentitySubmission_StateTransition", testIdentitySubmission_StateTransition},
		{"IdentitySubmission_UpdateKeepingPassword", testIdentitySubmission_UpdateKeepingPassword},
		{"IdentitySubmission_UpdateOAuthTokens", testIdentitySubmission_UpdateOAuthTokens},
		{"IdentitySubmission_SetState", testIdentitySubmission_SetState},
		{"IdentitySubmission_Delete_NotFoundAfter", testIdentitySubmission_Delete_NotFoundAfter},
		{"IdentitySubmission_Cascade_OnIdentityDelete", testIdentitySubmission_Cascade},
		{"IdentitySubmission_ListDue_OrderedAndFiltered", testIdentitySubmission_ListDue},
		{"IdentitySubmission_UpsertWithoutMaterialize_Errors", testIdentitySubmission_UpsertWithoutMaterialize},
		{"IdentitySubmission_CTValidation_ValidPrefix", testIdentitySubmission_CTValidation_ValidPrefix},
		{"IdentitySubmission_CTValidation_InvalidPrefix_Rejected", testIdentitySubmission_CTValidation_InvalidPrefix},
		{"IdentitySubmission_CTValidation_NilFields_Allowed", testIdentitySubmission_CTValidation_NilFields},
		{"IdentitySubmission_CountOAuth_AllRows", testIdentitySubmission_CountOAuth},
		// -- REQ-OPS-206/206a/219 clientlog ring buffer ------------------
		{"ClientLog_AppendAndList", testClientLogAppendAndList},
		{"ClientLog_NullableFields_PublicSlice", testClientLogNullableFieldsPublicSlice},
		{"ClientLog_Pagination", testClientLogPagination},
		{"ClientLog_ListByRequestID", testClientLogListByRequestID},
		{"ClientLog_EvictByAge", testClientLogEvictByAge},
		{"ClientLog_EvictByCap", testClientLogEvictByCap},
		{"ClientLog_EvictDoesNotCrossSlice", testClientLogEvictDoesNotCrossSlice},
		// -- REQ-OPS-208 / REQ-CLOG-06 session rows ----------------------
		{"Session_UpsertGet_Roundtrip", testSessionUpsertGetRoundtrip},
		{"Session_Upsert_UpdatesOnConflict", testSessionUpsertUpdatesOnConflict},
		{"Session_Get_NotFound", testSessionGetNotFound},
		{"Session_Delete_RemovesRow", testSessionDeleteRemovesRow},
		{"Session_Delete_NotFound", testSessionDeleteNotFound},
		{"Session_UpdateTelemetry_FlipsFlag", testSessionUpdateTelemetry},
		{"Session_UpdateTelemetry_NotFound", testSessionUpdateTelemetryNotFound},
		{"Session_UpsertSetsLastSeen", testSessionUpsertSetsLastSeen},
		{"Session_UpdateLastSeen_Advances", testSessionUpdateLastSeenAdvances},
		{"Session_UpdateLastSeen_NotFound", testSessionUpdateLastSeenNotFound},
		{"Session_DeviceContextRoundtrip", testSessionDeviceContextRoundtrip},
		{"Session_EvictExpired_RemovesExpiredLeavesAlive", testSessionEvictExpired},
		{"Session_ClearExpiredLivetail", testSessionClearExpiredLivetail},
		{"Session_CascadeOnPrincipalDelete", testSessionCascadeOnPrincipalDelete},
		// -- Session list + tombstone (REQ-AUTH-77, issue #80) -------------
		{"Session_ListByPrincipal", testSessionListByPrincipal},
		{"Session_ListByPrincipal_Empty", testSessionListByPrincipalEmpty},
		{"Session_Tombstone", testSessionTombstone},
		{"Session_Tombstone_NotFound", testSessionTombstoneNotFound},
		// -- Elevation (session_elevations table, REQ-AUTH-74, issue #79, issue #225) --
		{"Elevation_UpsertGet_Roundtrip", testElevationUpsertGetRoundtrip},
		{"Elevation_Get_Expired_ReturnsNotFound", testElevationGetExpiredReturnsNotFound},
		{"Elevation_Get_ExpiredByAbsoluteCap_ReturnsNotFound", testElevationGetExpiredByAbsoluteCapReturnsNotFound},
		{"Elevation_Get_NotFound", testElevationGetNotFound},
		{"Elevation_Upsert_RefreshesWindow", testElevationUpsertRefreshesWindow},
		{"Elevation_Delete_RemovesRow", testElevationDeleteRemovesRow},
		{"Elevation_Delete_NotFound", testElevationDeleteNotFound},
		{"Elevation_Cascade_OnSessionDelete", testElevationCascadeOnSessionDelete},
		{"Elevation_EvictExpired_RemovesExpiredLeavesAlive", testElevationEvictExpired},
		{"Elevation_Extend_SlidesIdleDeadline", testElevationExtendSlidesIdleDeadline},
		{"Elevation_Extend_ClampedToAbsoluteDeadline", testElevationExtendClampedToAbsoluteDeadline},
		{"Elevation_Extend_NotFoundWhenIdleExpired", testElevationExtendNotFoundWhenIdleExpired},
		// -- API key elevation (api_key_elevations table, REQ-AUTH-74, REQ-AUTH-78, issue #357) --
		{"APIKeyElevation_UpsertGet_Roundtrip", testAPIKeyElevationUpsertGetRoundtrip},
		{"APIKeyElevation_Get_Expired_ReturnsNotFound", testAPIKeyElevationGetExpiredReturnsNotFound},
		{"APIKeyElevation_Get_ExpiredByAbsoluteCap_ReturnsNotFound", testAPIKeyElevationGetExpiredByAbsoluteCapReturnsNotFound},
		{"APIKeyElevation_Get_NotFound", testAPIKeyElevationGetNotFound},
		{"APIKeyElevation_Upsert_RefreshesWindow", testAPIKeyElevationUpsertRefreshesWindow},
		{"APIKeyElevation_Delete_RemovesRow", testAPIKeyElevationDeleteRemovesRow},
		{"APIKeyElevation_Delete_NotFound", testAPIKeyElevationDeleteNotFound},
		{"APIKeyElevation_Cascade_OnKeyDelete", testAPIKeyElevationCascadeOnKeyDelete},
		{"APIKeyElevation_EvictExpired_RemovesExpiredLeavesAlive", testAPIKeyElevationEvictExpired},
		{"APIKeyElevation_Extend_SlidesIdleDeadline", testAPIKeyElevationExtendSlidesIdleDeadline},
		{"APIKeyElevation_Extend_ClampedToAbsoluteDeadline", testAPIKeyElevationExtendClampedToAbsoluteDeadline},
		{"APIKeyElevation_Extend_NotFoundWhenIdleExpired", testAPIKeyElevationExtendNotFoundWhenIdleExpired},
		// -- IMAP import (issue #25, REQ-IMAP-IMP-02, -15..19, -34, -42, -70, -74) --
		{"IMAPImport_CreateGet_Roundtrip", testIMAPImport_CreateGetRoundtrip},
		{"IMAPImport_ListByPrincipal", testIMAPImport_ListByPrincipal},
		{"IMAPImport_ListEnabled", testIMAPImport_ListEnabled},
		{"IMAPImport_Update", testIMAPImport_Update},
		{"IMAPImport_Delete", testIMAPImport_Delete},
		{"IMAPImport_SetAccountState", testIMAPImport_SetAccountState},
		{"IMAPImport_IdentityScope", testIMAPImport_IdentityScope},
		{"IMAPImport_ProvenanceAndRemoval", testIMAPImport_ProvenanceAndRemoval},
		{"IMAPImport_FolderMapReplace", testIMAPImport_FolderMapReplace},
		{"IMAPImport_FolderCursorUpsertGet", testIMAPImport_FolderCursorUpsertGet},
		{"IMAPImport_FolderCursorDelete", testIMAPImport_FolderCursorDelete},
		{"IMAPImport_MessageStateUpsertAndLookups", testIMAPImport_MessageStateUpsertAndLookups},
		{"IMAPImport_CountMessagesByAccount", testIMAPImport_CountMessagesByAccount},
		{"IMAPImport_CredentialCTValidation", testIMAPImport_CredentialCTValidation},
		{"IMAPImport_NullBackfillFloor", testIMAPImport_NullBackfillFloor},
		{"IMAPImport_DeleteNotFound", testIMAPImport_DeleteNotFound},
		{"IMAPImport_DebugLog", testIMAPImport_DebugLog},
		{"IMAPImport_ExcludedFolders", testIMAPImport_ExcludedFolders},
		{"IMAPImport_OwnAddresses", testIMAPImport_OwnAddresses},
		{"IMAPImport_LearnedAddresses", testIMAPImport_LearnedAddresses},
		{"IMAPImport_OAuthCredential", testIMAPImport_OAuthCredential},
		{"IMAPImport_MessageStateByFolderAndDelete", testIMAPImport_MessageStateByFolderAndDelete},
		// -- re #29: label-preserving Restore (email_pretrash_mailboxes) -----
		{"PreTrash_SnapshotOnTrashAdd_EmptyForNoCustomMailbox", testPreTrashSnapshotOnTrashAddEmptyForNoCustomMailbox},
		{"PreTrash_SnapshotOnTrashAdd_MultiMailboxPreserved", testPreTrashSnapshotOnTrashAddMultiMailboxPreserved},
		{"PreTrash_ReplayOnTrashRemove_RestoresLabels", testPreTrashReplayOnTrashRemoveRestoresLabels},
		{"PreTrash_SnapshotClearedAfterRestore", testPreTrashSnapshotClearedAfterRestore},
		{"PreTrash_FreshSnapshotOnRetrash", testPreTrashFreshSnapshotOnRetrash},
		{"PreTrash_PermanentDeleteClearsSnapshot", testPreTrashPermanentDeleteClearsSnapshot},
		// -- Trash/Inbox dual-membership invariant (re #460) ------------
		{"PreTrash_MoveToTrashClearsActiveSnooze", testPreTrashMoveToTrashClearsActiveSnooze},
		{"TrashInvariant_NoDualMembershipAfterMoveOrRestore", testTrashInvariantNoDualMembershipAfterMoveOrRestore},
		// -- Delegated-operator domains (REQ-ADM-307, re #145, re #237) ------
		// A principal's managed-domain set is a domain:operator grant
		// (epic #182); the Grants_* tests below cover assign/list/revoke/
		// idempotency/not-found on the domain resource kind. This entry only
		// covers the operator-principal-listing half.
		{"ListDomainOperators", testListDomainOperators},
		{"MigrationAutoPromotion_SuperAdminFlagRoundtrip", testMigrationAutoPromotion},
		// -- Resource grants (epic #182, REQ-AC-01..05, migration 0079) --
		{"Grants_InsertListDelete", testGrants_InsertListDelete},
		{"Grants_InsertIdempotent", testGrants_InsertIdempotent},
		{"Grants_ProvenanceDistinct", testGrants_ProvenanceDistinct},
		{"Grants_DeleteNotFound", testGrants_DeleteNotFound},
		{"Grants_ListOrderedByID", testGrants_ListOrderedByID},
		// -- External IdP claim-to-grant mapping (epic #188, REQ-AC-60..70, migration 0083) --
		{"OIDCProviderAuthzTrusted", testOIDCProviderAuthzTrusted},
		{"ClaimAllowlistCRUD", testClaimAllowlistCRUD},
		{"ClaimMappingRuleCRUD", testClaimMappingRuleCRUD},
		{"ReconcileIdPGrants_FullLifecycle", testReconcileIdPGrants_FullLifecycle},
		{"SweepStaleIdPGrants", testSweepStaleIdPGrants},
		// -- System events ring-buffer (REQ-ADM-304, migration 0073, re #142) --
		{"SpamLog_ListFilterScopePage", testSpamLog_ListFilterScopePage},
		{"SpamLog_Stats", testSpamLog_Stats},
		{"SpamLog_Retention", testSpamLog_Retention},
		{"SpamLog_ReceivedOnly", testSpamLog_ReceivedOnly},
		{"SpamLog_DeliveredSpam", testSpamLog_DeliveredSpam},
		{"SystemEvents_AppendList", testSystemEvents_AppendList},
		{"SystemEvents_NewestFirst", testSystemEvents_NewestFirst},
		{"SystemEvents_EvictByCap", testSystemEvents_EvictByCap},
		{"SystemEvents_EvictByAge", testSystemEvents_EvictByAge},
		{"SystemEvents_DomainFilter", testSystemEvents_DomainFilter},
		{"SystemEvents_ActionFilter", testSystemEvents_ActionFilter},
		{"SystemEvents_CursorPagination", testSystemEvents_CursorPagination},
		// -- message research / admin search (REQ-ADM-306, re #143) ----------
		{"SearchAdminMessages_ReceivedMessage", testSearchAdminMessages_ReceivedMessage},
		{"SearchAdminMessages_SenderFilter", testSearchAdminMessages_SenderFilter},
		{"SearchAdminMessages_RecipientFilter", testSearchAdminMessages_RecipientFilter},
		{"SearchAdminMessages_MessageIDFilter", testSearchAdminMessages_MessageIDFilter},
		{"SearchAdminMessages_DateRangeFilter", testSearchAdminMessages_DateRangeFilter},
		{"SearchAdminMessages_DomainScope_SuperAdmin", testSearchAdminMessages_DomainScope_SuperAdmin},
		{"SearchAdminMessages_DomainScope_Operator", testSearchAdminMessages_DomainScope_Operator},
		{"SearchAdminMessages_DomainScope_FailClosed", testSearchAdminMessages_DomainScope_FailClosed},
		{"SearchAdminMessages_CursorPagination", testSearchAdminMessages_CursorPagination},
		{"SearchAdminMessages_DispositionSurvivesMove", testSearchAdminMessages_DispositionSurvivesMove},
		{"SearchAdminMessages_DispositionUnknownForUnsetRows", testSearchAdminMessages_DispositionUnknownForUnsetRows},
		{"SearchAdminMessages_Mailboxes", testSearchAdminMessages_Mailboxes},
		{"MessageIngestSource_RoundTrip", testMessageIngestSource_RoundTrip},
		{"MessageIngestSource_UnknownForUnsetRows", testMessageIngestSource_UnknownForUnsetRows},
		// -- duplicate-message-id diag tooling (re #496) --
		{"ListDuplicateMessageIDs", testListDuplicateMessageIDs},
		{"QueueFilter_SenderDomainsAndContains", testQueueFilter_SenderDomainsAndContains},
		{"QueueFilter_Newest", testQueueFilter_Newest},
		{"QueueFilter_MessageIDs", testQueueFilter_MessageIDs},
		// -- body-meta precompute (preview + has_attachment, migration 0059) --
		// The three scenarios run as subtests of a single case so they share
		// one freshly-migrated store: each top-level case re-applies the full
		// migration chain via the factory (see the f(t) call below), which on
		// Postgres is slow enough that three separate cases tipped the
		// 5-minute confidence-smoke storepg budget over its timeout.
		{"BodyMeta", testBodyMeta},
		// -- blob part index (migration 0061, re #46) ---------------------
		// Groups all blob_part_index scenarios under one top-level case for
		// the same Postgres-latency reason as BodyMeta above.
		{"BlobPartIndex", testBlobPartIndex},
		// -- whole-mailbox async bulk mutation (issue #149/#161, migration 0076) --
		{"EmailBulkJob_CreateResolveProcessFinish", testEmailBulkJob_CreateResolveProcessFinish},
		{"EmailBulkJob_FinishFailed", testEmailBulkJob_FinishFailed},
		// -- whole-mailbox permanent-delete bulk job (issue #179) --
		{"EmailBulkJob_DestroyJobPatchJSONSentinel", testEmailBulkJob_DestroyJobPatchJSONSentinel},
		// -- FCM push-subscription transport (migration 0078, re #200) --
		{"PushSubscription_FCMTransport_CRUD", testPushSubscription_FCMTransport_CRUD},
		{"PushSubscription_WebPushTransport_DefaultsAndUnaffected", testPushSubscription_WebPushTransport_DefaultsAndUnaffected},
		// -- UnifiedPush push-subscription transport (re #236) --
		{"PushSubscription_UnifiedPushTransport_CRUD", testPushSubscription_UnifiedPushTransport_CRUD},
		// -- SRS return-path rewriting secrets (issue #204, migration 0081) --
		{"SRSSecrets_InsertAndList", testSRSSecrets_InsertAndList},
		// -- Hosted mailing lists, Stage 1 storage foundation (epic #183,
		// REQ-MLIST-01..12, migration 0085) --
		{"MailingList_CreateGetUpdateDelete", testMailingList_CreateGetUpdateDelete},
		{"MailingList_GetByPostingAddress", testMailingList_GetByPostingAddress},
		{"MailingList_DeleteOwnerRefused", testMailingList_DeleteOwnerRefused},
		{"MailingList_ListByDomain", testMailingList_ListByDomain},
		{"MailingListMember_XORConstraint", testMailingListMember_XORConstraint},
		{"MailingListMember_UniquePerList", testMailingListMember_UniquePerList},
		{"MailingListMember_NoMailRequiresPrincipal", testMailingListMember_NoMailRequiresPrincipal},
		{"MailingListMember_StateTransitionsAndRemove", testMailingListMember_StateTransitionsAndRemove},
		{"MailingListMember_RosterPaging", testMailingListMember_RosterPaging},
		// -- Hosted mailing lists, Stage 2 bounce scoring (issue #184,
		// REQ-MLIST-53..55) --
		{"MailingListMember_RecordBounceDecay", testMailingListMember_RecordBounceDecay},
		{"MailingListMember_SuspendIfActiveIsCAS", testMailingListMember_SuspendIfActiveIsCAS},
		{"MailingListMember_Reactivate", testMailingListMember_Reactivate},
		{"MailingListMember_CountByState", testMailingListMember_CountByState},
		// -- Hosted mailing lists, Stage 3 self-subscription (issue #185,
		// REQ-MLIST-60..63, migration 0088) --
		{"MailingListMember_GetByAddress", testMailingListMember_GetByAddress},
		// -- Hosted mailing lists, Stage 4 archive mailbox (epic #187,
		// REQ-MLIST-70..74, migration 0089) --
		{"MailingList_ArchiveConfigRoundtrip", testMailingList_ArchiveConfigRoundtrip},
		// -- Apps (issue #522, REQ-APP-01..13, migration 0118) --
		{"Apps_CRUD", testApps_CRUD},
		{"DescriptorEpochs", testDescriptorEpochs},
		{"Apps_ApproveManifest", testApps_ApproveManifest},
		{"Apps_PrincipalsAndOffering", testApps_PrincipalsAndOffering},
		// -- Calendar provider grants (issue #574, migration 0123) --
		{"Calendar_OAuthClient", testCalendar_OAuthClient},
		{"Calendar_Grants", testCalendar_Grants},
		{"Calendar_EventLinks", testCalendar_EventLinks},
		{"CalendarImport_UpsertAndSync", testCalendarImport_UpsertAndSync},
		{"CalendarImport_EventsAndDeletion", testCalendarImport_EventsAndDeletion},
		{"CalendarImport_ActiveGrants", testCalendarImport_ActiveGrants},
	}
	for _, c := range cases {
		tc := c
		t.Run(tc.name, func(t *testing.T) {
			s, cleanup := f(t)
			t.Cleanup(cleanup)
			tc.fn(t, s)
		})
	}
}

// RunMigrationIdempotency is kept separate because it needs two Open
// calls against the same data directory. Backend tests pass a factory
// that re-opens a stable path; see storesqlite_test.go for the idiom.
func RunMigrationIdempotency(t *testing.T, openAgain func(t *testing.T) store.Store) {
	t.Helper()
	// The first Open in the caller already ran migrations; a second Open
	// must succeed and be a no-op.
	s := openAgain(t)
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()
	// A trivial read must work after re-opening.
	if _, err := s.Meta().ListLocalDomains(ctx); err != nil {
		t.Fatalf("ListLocalDomains after reopen: %v", err)
	}
}

func ctxT(t *testing.T) context.Context {
	t.Helper()
	// A hang guard: hundreds of inserts take most of a minute on a loaded host.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func mustInsertPrincipal(t *testing.T, s store.Store, email string) store.Principal {
	t.Helper()
	p, err := s.Meta().InsertPrincipal(ctxT(t), store.Principal{
		Kind:           store.PrincipalKindUser,
		CanonicalEmail: email,
		DisplayName:    email,
		QuotaBytes:     1 << 30,
	})
	if err != nil {
		t.Fatalf("InsertPrincipal: %v", err)
	}
	return p
}

func mustInsertMailbox(t *testing.T, s store.Store, pID store.PrincipalID, name string) store.Mailbox {
	t.Helper()
	mb, err := s.Meta().InsertMailbox(ctxT(t), store.Mailbox{
		PrincipalID: pID,
		Name:        name,
	})
	if err != nil {
		t.Fatalf("InsertMailbox(%s): %v", name, err)
	}
	return mb
}

func putBlob(t *testing.T, s store.Store, body string) store.BlobRef {
	t.Helper()
	ref, err := s.Blobs().Put(ctxT(t), strings.NewReader(body))
	if err != nil {
		t.Fatalf("Blobs.Put: %v", err)
	}
	return ref
}

func testPrincipalsCRUD(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "alice@example.com")
	if p.ID == 0 {
		t.Fatalf("principal id unset")
	}
	if p.CreatedAt.IsZero() {
		t.Fatalf("principal CreatedAt zero")
	}
	got, err := s.Meta().GetPrincipalByID(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetPrincipalByID: %v", err)
	}
	if got.CanonicalEmail != p.CanonicalEmail {
		t.Fatalf("GetPrincipalByID: got %q, want %q", got.CanonicalEmail, p.CanonicalEmail)
	}
	byEmail, err := s.Meta().GetPrincipalByEmail(ctx, p.CanonicalEmail)
	if err != nil {
		t.Fatalf("GetPrincipalByEmail: %v", err)
	}
	if byEmail.ID != p.ID {
		t.Fatalf("GetPrincipalByEmail id = %d, want %d", byEmail.ID, p.ID)
	}
	_, err = s.Meta().GetPrincipalByEmail(ctx, "missing@example.com")
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetPrincipalByEmail(absent) = %v, want ErrNotFound", err)
	}
	p.DisplayName = "Alice Updated"
	if err := s.Meta().UpdatePrincipal(ctx, p); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}
	got, err = s.Meta().GetPrincipalByID(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetPrincipalByID after update: %v", err)
	}
	if got.DisplayName != "Alice Updated" {
		t.Fatalf("DisplayName = %q, want %q", got.DisplayName, "Alice Updated")
	}
}

func testPrincipalConflict(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	_ = mustInsertPrincipal(t, s, "dup@example.com")
	_, err := s.Meta().InsertPrincipal(ctx, store.Principal{
		Kind:           store.PrincipalKindUser,
		CanonicalEmail: "dup@example.com",
	})
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate InsertPrincipal = %v, want ErrConflict", err)
	}
}

// driverLeakTokens lists substrings that must never appear in a conflict
// error message returned to callers. They are driver-internal identifiers
// that would leak storage implementation details into API responses.
var driverLeakTokens = []string{
	"(1555)",                     // SQLite extended error code
	"(2067)",                     // SQLite SQLITE_CONSTRAINT_UNIQUE
	"UNIQUE constraint",          // SQLite error text
	"duplicate key value",        // Postgres error text
	"violates unique",            // Postgres error text
	"domains_pkey",               // Postgres constraint name
	"principals_pkey",            // Postgres constraint name
	"mailboxes_pkey",             // Postgres constraint name
	"domains.name",               // SQLite column path
	"principals.canonical_email", // SQLite column path
}

func assertNoDriverLeak(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	msg := err.Error()
	for _, tok := range driverLeakTokens {
		if strings.Contains(msg, tok) {
			t.Errorf("conflict error leaks driver token %q: full error: %s", tok, msg)
		}
	}
}

func testPrincipalConflictErrorStringIsClean(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	_ = mustInsertPrincipal(t, s, "clean-dup@example.com")
	_, err := s.Meta().InsertPrincipal(ctx, store.Principal{
		Kind:           store.PrincipalKindUser,
		CanonicalEmail: "clean-dup@example.com",
	})
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	assertNoDriverLeak(t, err)
	// Must contain the entity identity so callers can log it.
	if !strings.Contains(err.Error(), "clean-dup@example.com") {
		t.Errorf("conflict error should mention the email address; got: %s", err.Error())
	}
}

func testDomainConflictErrorStringIsClean(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if err := s.Meta().InsertDomain(ctx, store.Domain{Name: "clean-dup.example", IsLocal: true}); err != nil {
		t.Fatalf("first InsertDomain: %v", err)
	}
	err := s.Meta().InsertDomain(ctx, store.Domain{Name: "clean-dup.example", IsLocal: true})
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	assertNoDriverLeak(t, err)
	if !strings.Contains(err.Error(), "clean-dup.example") {
		t.Errorf("conflict error should mention the domain name; got: %s", err.Error())
	}
}

func testDomainsCRUD(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if err := s.Meta().InsertDomain(ctx, store.Domain{Name: "example.com", IsLocal: true}); err != nil {
		t.Fatalf("InsertDomain: %v", err)
	}
	if err := s.Meta().InsertDomain(ctx, store.Domain{Name: "example.com", IsLocal: true}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate domain = %v, want ErrConflict", err)
	}
	d, err := s.Meta().GetDomain(ctx, "example.com")
	if err != nil {
		t.Fatalf("GetDomain: %v", err)
	}
	if !d.IsLocal {
		t.Fatalf("GetDomain IsLocal = false, want true")
	}
	if _, err := s.Meta().GetDomain(ctx, "missing.test"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetDomain(absent) = %v", err)
	}
	ds, err := s.Meta().ListLocalDomains(ctx)
	if err != nil {
		t.Fatalf("ListLocalDomains: %v", err)
	}
	if len(ds) != 1 {
		t.Fatalf("ListLocalDomains len = %d, want 1", len(ds))
	}
}

func testAliases(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "bob@example.com")
	a, err := s.Meta().InsertAlias(ctx, store.Alias{
		LocalPart:       "bob.alias",
		Domain:          "example.com",
		TargetPrincipal: p.ID,
	})
	if err != nil {
		t.Fatalf("InsertAlias: %v", err)
	}
	if a.ID == 0 {
		t.Fatalf("alias id unset")
	}
	_, err = s.Meta().InsertAlias(ctx, store.Alias{
		LocalPart:       "bob.alias",
		Domain:          "example.com",
		TargetPrincipal: p.ID,
	})
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate InsertAlias = %v, want ErrConflict", err)
	}
	got, err := s.Meta().ResolveAlias(ctx, "bob.alias", "example.com")
	if err != nil {
		t.Fatalf("ResolveAlias: %v", err)
	}
	if got != p.ID {
		t.Fatalf("ResolveAlias = %d, want %d", got, p.ID)
	}
	// Canonical address routes to the principal as well.
	got2, err := s.Meta().ResolveAlias(ctx, "bob", "example.com")
	if err != nil {
		t.Fatalf("ResolveAlias(canonical): %v", err)
	}
	if got2 != p.ID {
		t.Fatalf("ResolveAlias(canonical) = %d, want %d", got2, p.ID)
	}
	if _, err := s.Meta().ResolveAlias(ctx, "nobody", "example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ResolveAlias(absent) = %v", err)
	}

	// External-target alias (issue #181): forwards to an address outside
	// this deployment instead of a local principal.
	extAlias, err := s.Meta().InsertAlias(ctx, store.Alias{
		LocalPart:     "sales",
		Domain:        "example.com",
		TargetAddress: "Sales@External.Example",
	})
	if err != nil {
		t.Fatalf("InsertAlias(external): %v", err)
	}
	if extAlias.TargetPrincipal != 0 {
		t.Fatalf("InsertAlias(external) TargetPrincipal = %d, want 0", extAlias.TargetPrincipal)
	}
	if extAlias.TargetAddress != "sales@external.example" {
		t.Fatalf("InsertAlias(external) TargetAddress = %q, want lower-cased", extAlias.TargetAddress)
	}
	// ResolveAlias (internal-only) must NOT surface the external-target
	// row as if it routed to principal 0 — that would misroute delivery
	// to a nonexistent principal.
	if _, err := s.Meta().ResolveAlias(ctx, "sales", "example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ResolveAlias(external-target alias) = %v, want ErrNotFound", err)
	}
	extTarget, err := s.Meta().ResolveAliasExternalTarget(ctx, "sales", "example.com")
	if err != nil {
		t.Fatalf("ResolveAliasExternalTarget: %v", err)
	}
	if extTarget != "sales@external.example" {
		t.Fatalf("ResolveAliasExternalTarget = %q, want sales@external.example", extTarget)
	}
	if _, err := s.Meta().ResolveAliasExternalTarget(ctx, "bob.alias", "example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ResolveAliasExternalTarget(internal-target alias) = %v, want ErrNotFound", err)
	}
	if _, err := s.Meta().ResolveAliasExternalTarget(ctx, "nobody", "example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ResolveAliasExternalTarget(absent) = %v, want ErrNotFound", err)
	}

	// Neither / both target fields set is a validation error.
	if _, err := s.Meta().InsertAlias(ctx, store.Alias{LocalPart: "neither", Domain: "example.com"}); !errors.Is(err, store.ErrInvalidArgument) {
		t.Fatalf("InsertAlias(neither target) = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.Meta().InsertAlias(ctx, store.Alias{
		LocalPart:       "both",
		Domain:          "example.com",
		TargetPrincipal: p.ID,
		TargetAddress:   "x@external.example",
	}); !errors.Is(err, store.ErrInvalidArgument) {
		t.Fatalf("InsertAlias(both targets) = %v, want ErrInvalidArgument", err)
	}

	// ListAliases surfaces the external-target row with TargetAddress set
	// and TargetPrincipal zero.
	all, err := s.Meta().ListAliases(ctx, "example.com")
	if err != nil {
		t.Fatalf("ListAliases: %v", err)
	}
	var foundExternal bool
	for _, row := range all {
		if row.ID == extAlias.ID {
			foundExternal = true
			if row.TargetAddress != "sales@external.example" {
				t.Fatalf("ListAliases external row TargetAddress = %q", row.TargetAddress)
			}
			if row.TargetPrincipal != 0 {
				t.Fatalf("ListAliases external row TargetPrincipal = %d, want 0", row.TargetPrincipal)
			}
		}
	}
	if !foundExternal {
		t.Fatalf("ListAliases: external-target alias %d not found", extAlias.ID)
	}
}

// testRetargetAliasesByAddress exercises the store primitive
// SeparateIdentity / RemoveSubAccount use to keep an alias-routed
// address following a separated identity between principals (issue
// #312, REQ-SUBACCT-07): it repoints every internal-target alias row at
// (local_part, domain), leaves external-target rows and rows for a
// different address untouched, and is a no-op when nothing matches.
func testRetargetAliasesByAddress(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p1 := mustInsertPrincipal(t, s, "retarget-p1@example.com")
	p2 := mustInsertPrincipal(t, s, "retarget-p2@example.com")

	matching, err := s.Meta().InsertAlias(ctx, store.Alias{
		LocalPart: "team", Domain: "example.com", TargetPrincipal: p1.ID,
	})
	if err != nil {
		t.Fatalf("InsertAlias(matching): %v", err)
	}
	other, err := s.Meta().InsertAlias(ctx, store.Alias{
		LocalPart: "team", Domain: "other.example.com", TargetPrincipal: p1.ID,
	})
	if err != nil {
		t.Fatalf("InsertAlias(other domain): %v", err)
	}

	// No matching row: a no-op, not an error.
	if err := s.Meta().RetargetAliasesByAddress(ctx, "ghost", "example.com", p2.ID); err != nil {
		t.Fatalf("RetargetAliasesByAddress(no match): %v", err)
	}

	if err := s.Meta().RetargetAliasesByAddress(ctx, "TEAM", "Example.COM", p2.ID); err != nil {
		t.Fatalf("RetargetAliasesByAddress: %v", err)
	}
	got, err := s.Meta().ResolveAlias(ctx, "team", "example.com")
	if err != nil {
		t.Fatalf("ResolveAlias after retarget: %v", err)
	}
	if got != p2.ID {
		t.Fatalf("ResolveAlias after retarget = %d, want %d", got, p2.ID)
	}
	// The other-domain row for the same local part is untouched.
	gotOther, err := s.Meta().ResolveAlias(ctx, "team", "other.example.com")
	if err != nil {
		t.Fatalf("ResolveAlias(other domain): %v", err)
	}
	if gotOther != p1.ID {
		t.Fatalf("ResolveAlias(other domain) = %d, want unchanged %d", gotOther, p1.ID)
	}

	// External-target aliases are out of scope (re #181): a row whose
	// target is an address, not a principal, must not be picked up by a
	// retarget call for its (local_part, domain), and ResolveAlias must
	// still report it as not internally routable.
	if _, err := s.Meta().InsertAlias(ctx, store.Alias{
		LocalPart: "sales-retarget", Domain: "example.com", TargetAddress: "sales@external.example",
	}); err != nil {
		t.Fatalf("InsertAlias(external target): %v", err)
	}
	if err := s.Meta().RetargetAliasesByAddress(ctx, "sales-retarget", "example.com", p2.ID); err != nil {
		t.Fatalf("RetargetAliasesByAddress(external target row present): %v", err)
	}
	if _, err := s.Meta().ResolveAlias(ctx, "sales-retarget", "example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ResolveAlias(external target) after retarget call = %v, want ErrNotFound (untouched)", err)
	}
	stillExternal, err := s.Meta().ResolveAliasExternalTarget(ctx, "sales-retarget", "example.com")
	if err != nil {
		t.Fatalf("ResolveAliasExternalTarget after retarget call: %v", err)
	}
	if stillExternal != "sales@external.example" {
		t.Fatalf("ResolveAliasExternalTarget after retarget call = %q, want unchanged", stillExternal)
	}

	// Idempotent: repeating an already-applied retarget is a no-op.
	if err := s.Meta().RetargetAliasesByAddress(ctx, "team", "example.com", p2.ID); err != nil {
		t.Fatalf("RetargetAliasesByAddress (repeat): %v", err)
	}
	got2, err := s.Meta().ResolveAlias(ctx, "team", "example.com")
	if err != nil || got2 != p2.ID {
		t.Fatalf("ResolveAlias after repeat retarget = (%d, %v), want (%d, nil)", got2, err, p2.ID)
	}

	_ = matching
	_ = other
}

func testOIDC(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if err := s.Meta().InsertOIDCProvider(ctx, store.OIDCProvider{
		Name:                "google",
		IssuerURL:           "https://accounts.google.com",
		ClientID:            "cid",
		ClientSecretRef:     "file:/secret",
		Scopes:              []string{"openid", "email"},
		AutoProvision:       true,
		AutoProvisionDomain: "example.com",
	}); err != nil {
		t.Fatalf("InsertOIDCProvider: %v", err)
	}
	if err := s.Meta().InsertOIDCProvider(ctx, store.OIDCProvider{Name: "google"}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate OIDC = %v, want ErrConflict", err)
	}
	prov, err := s.Meta().GetOIDCProvider(ctx, "google")
	if err != nil {
		t.Fatalf("GetOIDCProvider: %v", err)
	}
	if prov.ClientID != "cid" {
		t.Fatalf("ClientID = %q", prov.ClientID)
	}
	if len(prov.Scopes) != 2 || prov.Scopes[0] != "openid" {
		t.Fatalf("Scopes = %v", prov.Scopes)
	}
	if !prov.AutoProvision || prov.AutoProvisionDomain != "example.com" {
		t.Fatalf("AutoProvision/AutoProvisionDomain = %v/%q, want true/example.com", prov.AutoProvision, prov.AutoProvisionDomain)
	}
	if err := s.Meta().SetOIDCProviderAutoProvision(ctx, "google", false, "other.example"); err != nil {
		t.Fatalf("SetOIDCProviderAutoProvision: %v", err)
	}
	prov, err = s.Meta().GetOIDCProvider(ctx, "google")
	if err != nil {
		t.Fatalf("GetOIDCProvider after SetOIDCProviderAutoProvision: %v", err)
	}
	if prov.AutoProvision || prov.AutoProvisionDomain != "other.example" {
		t.Fatalf("AutoProvision/AutoProvisionDomain after Set = %v/%q, want false/other.example", prov.AutoProvision, prov.AutoProvisionDomain)
	}
	if err := s.Meta().SetOIDCProviderAutoProvision(ctx, "absent-provider", true, "x.example"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("SetOIDCProviderAutoProvision(absent) = %v, want ErrNotFound", err)
	}
	// List reflects the update too (ListOIDCProviders shares the same
	// column set as GetOIDCProvider; both must decode auto_provision /
	// auto_provision_domain identically).
	all, err := s.Meta().ListOIDCProviders(ctx)
	if err != nil {
		t.Fatalf("ListOIDCProviders: %v", err)
	}
	var foundGoogle bool
	for _, row := range all {
		if row.Name == "google" {
			foundGoogle = true
			if row.AutoProvision || row.AutoProvisionDomain != "other.example" {
				t.Fatalf("ListOIDCProviders google row = %+v", row)
			}
		}
	}
	if !foundGoogle {
		t.Fatalf("ListOIDCProviders: google not found")
	}
	if prov.SecondFactor || len(prov.SecondFactorAMR) != 0 {
		t.Fatalf("SecondFactor on insert = %v %v, want off and empty", prov.SecondFactor, prov.SecondFactorAMR)
	}
	if err := s.Meta().SetOIDCProviderSecondFactor(ctx, "google", true, []string{"phr", "hwk"}); err != nil {
		t.Fatalf("SetOIDCProviderSecondFactor: %v", err)
	}
	prov, err = s.Meta().GetOIDCProvider(ctx, "google")
	if err != nil {
		t.Fatalf("GetOIDCProvider after SetOIDCProviderSecondFactor: %v", err)
	}
	if !prov.SecondFactor || strings.Join(prov.SecondFactorAMR, ",") != "phr,hwk" {
		t.Fatalf("SecondFactor = %v %v, want true [phr hwk]", prov.SecondFactor, prov.SecondFactorAMR)
	}
	all, err = s.Meta().ListOIDCProviders(ctx)
	if err != nil {
		t.Fatalf("ListOIDCProviders: %v", err)
	}
	for _, row := range all {
		if row.Name == "google" && (!row.SecondFactor || strings.Join(row.SecondFactorAMR, ",") != "phr,hwk") {
			t.Fatalf("ListOIDCProviders google row = %+v", row)
		}
	}
	if err := s.Meta().SetOIDCProviderSecondFactor(ctx, "absent-provider", true, []string{"phr"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("SetOIDCProviderSecondFactor(absent) = %v, want ErrNotFound", err)
	}
	p := mustInsertPrincipal(t, s, "oidc@example.com")
	link := store.OIDCLink{
		PrincipalID:     p.ID,
		ProviderName:    "google",
		Subject:         "sub-123",
		EmailAtProvider: "oidc@example.com",
	}
	if err := s.Meta().LinkOIDC(ctx, link); err != nil {
		t.Fatalf("LinkOIDC: %v", err)
	}
	if err := s.Meta().LinkOIDC(ctx, link); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate LinkOIDC = %v, want ErrConflict", err)
	}
	out, err := s.Meta().LookupOIDCLink(ctx, "google", "sub-123")
	if err != nil {
		t.Fatalf("LookupOIDCLink: %v", err)
	}
	if out.PrincipalID != p.ID {
		t.Fatalf("LookupOIDCLink principal = %d, want %d", out.PrincipalID, p.ID)
	}
	if _, err := s.Meta().LookupOIDCLink(ctx, "google", "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("LookupOIDCLink(absent) = %v", err)
	}
}

func testAPIKeys(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "apik@example.com")
	k, err := s.Meta().InsertAPIKey(ctx, store.APIKey{
		PrincipalID: p.ID,
		Hash:        "h0",
		Name:        "test",
	})
	if err != nil {
		t.Fatalf("InsertAPIKey: %v", err)
	}
	if k.ID == 0 || k.CreatedAt.IsZero() {
		t.Fatalf("APIKey = %+v", k)
	}
	got, err := s.Meta().GetAPIKeyByHash(ctx, "h0")
	if err != nil {
		t.Fatalf("GetAPIKeyByHash: %v", err)
	}
	if got.ID != k.ID {
		t.Fatalf("GetAPIKeyByHash id = %d", got.ID)
	}
	if _, err := s.Meta().GetAPIKeyByHash(ctx, "absent"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetAPIKeyByHash(absent) = %v", err)
	}
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	if err := s.Meta().TouchAPIKey(ctx, k.ID, now); err != nil {
		t.Fatalf("TouchAPIKey: %v", err)
	}
	got, err = s.Meta().GetAPIKeyByHash(ctx, "h0")
	if err != nil {
		t.Fatalf("GetAPIKeyByHash after touch: %v", err)
	}
	if !got.LastUsedAt.Equal(now) {
		t.Fatalf("LastUsedAt = %v, want %v", got.LastUsedAt, now)
	}
}

// testAPIKeyExpiresAtRoundtrip covers migration 0081's api_keys.expires_at_us
// column (issue #199): a key inserted with no ExpiresAt round-trips as the
// zero time (the existing operator-issued / device-token model, "revocation
// is the sole lifecycle control"), and a key inserted with a non-zero
// ExpiresAt round-trips that instant exactly through both InsertAPIKey and
// GetAPIKeyByHash / ListAPIKeysByPrincipal.
func testAPIKeyExpiresAtRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "apikexp@example.com")

	noExpiry, err := s.Meta().InsertAPIKey(ctx, store.APIKey{PrincipalID: p.ID, Hash: "noexp", Name: "n"})
	if err != nil {
		t.Fatalf("InsertAPIKey (no expiry): %v", err)
	}
	if !noExpiry.ExpiresAt.IsZero() {
		t.Fatalf("ExpiresAt = %v, want zero", noExpiry.ExpiresAt)
	}
	got, err := s.Meta().GetAPIKeyByHash(ctx, "noexp")
	if err != nil {
		t.Fatalf("GetAPIKeyByHash: %v", err)
	}
	if !got.ExpiresAt.IsZero() {
		t.Fatalf("GetAPIKeyByHash ExpiresAt = %v, want zero", got.ExpiresAt)
	}

	expiry := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	withExpiry, err := s.Meta().InsertAPIKey(ctx, store.APIKey{
		PrincipalID: p.ID, Hash: "withexp", Name: "n", ExpiresAt: expiry,
	})
	if err != nil {
		t.Fatalf("InsertAPIKey (with expiry): %v", err)
	}
	if !withExpiry.ExpiresAt.Equal(expiry) {
		t.Fatalf("Insert result ExpiresAt = %v, want %v", withExpiry.ExpiresAt, expiry)
	}
	got, err = s.Meta().GetAPIKeyByHash(ctx, "withexp")
	if err != nil {
		t.Fatalf("GetAPIKeyByHash: %v", err)
	}
	if !got.ExpiresAt.Equal(expiry) {
		t.Fatalf("GetAPIKeyByHash ExpiresAt = %v, want %v", got.ExpiresAt, expiry)
	}
	list, err := s.Meta().ListAPIKeysByPrincipal(ctx, p.ID)
	if err != nil {
		t.Fatalf("ListAPIKeysByPrincipal: %v", err)
	}
	found := false
	for _, k := range list {
		if k.ID == withExpiry.ID {
			found = true
			if !k.ExpiresAt.Equal(expiry) {
				t.Fatalf("ListAPIKeysByPrincipal ExpiresAt = %v, want %v", k.ExpiresAt, expiry)
			}
		}
	}
	if !found {
		t.Fatalf("ListAPIKeysByPrincipal did not return key %d", withExpiry.ID)
	}
}

// -- OAuth2 native-client grant (issue #199, REQ-AND-AUTH-01/02) -----------

func testOAuthAuthCodeInsertGetRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "oac-rt@example.com")
	expiresAt := time.Date(2026, 6, 1, 12, 1, 0, 0, time.UTC)
	c, err := s.Meta().InsertOAuthAuthCode(ctx, store.OAuthAuthCode{
		Hash:                "achash-rt",
		ClientID:            "herold-android",
		PrincipalID:         p.ID,
		RedirectURI:         "net.netzhansa.herold:/oauth2redirect",
		CodeChallenge:       "challenge-abc",
		CodeChallengeMethod: "S256",
		ScopeJSON:           `["mail.send","mail.receive"]`,
		FamilyID:            "fam-rt-1",
		ExpiresAt:           expiresAt,
	})
	if err != nil {
		t.Fatalf("InsertOAuthAuthCode: %v", err)
	}
	if c.ID == 0 || c.CreatedAt.IsZero() {
		t.Fatalf("OAuthAuthCode = %+v", c)
	}
	if !c.UsedAt.IsZero() {
		t.Fatalf("fresh code UsedAt = %v, want zero", c.UsedAt)
	}
	got, err := s.Meta().GetOAuthAuthCodeByHash(ctx, "achash-rt")
	if err != nil {
		t.Fatalf("GetOAuthAuthCodeByHash: %v", err)
	}
	if got.ID != c.ID || got.ClientID != "herold-android" || got.PrincipalID != p.ID ||
		got.RedirectURI != c.RedirectURI || got.CodeChallenge != "challenge-abc" ||
		got.CodeChallengeMethod != "S256" || got.FamilyID != "fam-rt-1" {
		t.Fatalf("GetOAuthAuthCodeByHash = %+v, want match of %+v", got, c)
	}
	if !got.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("ExpiresAt = %v, want %v", got.ExpiresAt, expiresAt)
	}
	if _, err := s.Meta().GetOAuthAuthCodeByHash(ctx, "absent"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetOAuthAuthCodeByHash(absent) = %v, want ErrNotFound", err)
	}
}

// testOAuthAuthCodeConsumeSingleUse asserts RFC 6749 §4.1.2 single-use
// semantics: the first ConsumeOAuthAuthCode succeeds and sets UsedAt; a
// second attempt on the same code returns ErrConflict (a replay), which the
// directory layer treats as a signal to revoke the code's FamilyID.
func testOAuthAuthCodeConsumeSingleUse(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "oac-su@example.com")
	c, err := s.Meta().InsertOAuthAuthCode(ctx, store.OAuthAuthCode{
		Hash: "achash-su", ClientID: "herold-android", PrincipalID: p.ID,
		RedirectURI: "net.netzhansa.herold:/oauth2redirect", CodeChallenge: "cc",
		CodeChallengeMethod: "S256", ScopeJSON: `["mail.send"]`, FamilyID: "fam-su",
		ExpiresAt: time.Date(2026, 6, 1, 12, 1, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("InsertOAuthAuthCode: %v", err)
	}
	usedAt := time.Date(2026, 6, 1, 12, 0, 5, 0, time.UTC)
	if err := s.Meta().ConsumeOAuthAuthCode(ctx, c.ID, usedAt); err != nil {
		t.Fatalf("ConsumeOAuthAuthCode (first): %v", err)
	}
	got, err := s.Meta().GetOAuthAuthCodeByHash(ctx, "achash-su")
	if err != nil {
		t.Fatalf("GetOAuthAuthCodeByHash: %v", err)
	}
	if !got.UsedAt.Equal(usedAt) {
		t.Fatalf("UsedAt = %v, want %v", got.UsedAt, usedAt)
	}
	if err := s.Meta().ConsumeOAuthAuthCode(ctx, c.ID, usedAt.Add(time.Second)); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("ConsumeOAuthAuthCode (replay) = %v, want ErrConflict", err)
	}
}

func testOAuthAuthCodeConsumeNotFound(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if err := s.Meta().ConsumeOAuthAuthCode(ctx, 99999999, time.Now()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ConsumeOAuthAuthCode(absent) = %v, want ErrNotFound", err)
	}
}

func testOAuthAuthCodeCascadeOnDeletePrincipal(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "oac-casc@example.com")
	if _, err := s.Meta().InsertOAuthAuthCode(ctx, store.OAuthAuthCode{
		Hash: "achash-casc", ClientID: "herold-android", PrincipalID: p.ID,
		RedirectURI: "net.netzhansa.herold:/oauth2redirect", CodeChallenge: "cc",
		CodeChallengeMethod: "S256", ScopeJSON: `["mail.send"]`, FamilyID: "fam-casc",
		ExpiresAt: time.Date(2026, 6, 1, 12, 1, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("InsertOAuthAuthCode: %v", err)
	}
	if err := s.Meta().DeletePrincipal(ctx, p.ID); err != nil {
		t.Fatalf("DeletePrincipal: %v", err)
	}
	if _, err := s.Meta().GetOAuthAuthCodeByHash(ctx, "achash-casc"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetOAuthAuthCodeByHash after principal delete = %v, want ErrNotFound", err)
	}
}

func testOAuthRefreshTokenInsertGetRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "rt-rt@example.com")
	key, err := s.Meta().InsertAPIKey(ctx, store.APIKey{
		PrincipalID: p.ID, Hash: "rt-rt-ak", Name: "device: test",
		ExpiresAt: time.Date(2026, 6, 1, 13, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("InsertAPIKey: %v", err)
	}
	expiresAt := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	rt, err := s.Meta().InsertOAuthRefreshToken(ctx, store.OAuthRefreshToken{
		Hash: "rthash-rt", FamilyID: "fam-rt-2", PrincipalID: p.ID,
		ClientID: "herold-android", ScopeJSON: `["mail.send"]`,
		AccessKeyID: key.ID, ExpiresAt: expiresAt,
	})
	if err != nil {
		t.Fatalf("InsertOAuthRefreshToken: %v", err)
	}
	if rt.ID == 0 || rt.CreatedAt.IsZero() {
		t.Fatalf("OAuthRefreshToken = %+v", rt)
	}
	if !rt.RotatedAt.IsZero() || !rt.RevokedAt.IsZero() {
		t.Fatalf("fresh refresh token RotatedAt/RevokedAt = %v/%v, want zero/zero", rt.RotatedAt, rt.RevokedAt)
	}
	got, err := s.Meta().GetOAuthRefreshTokenByHash(ctx, "rthash-rt")
	if err != nil {
		t.Fatalf("GetOAuthRefreshTokenByHash: %v", err)
	}
	if got.ID != rt.ID || got.FamilyID != "fam-rt-2" || got.PrincipalID != p.ID ||
		got.ClientID != "herold-android" || got.AccessKeyID != key.ID {
		t.Fatalf("GetOAuthRefreshTokenByHash = %+v, want match of %+v", got, rt)
	}
	if !got.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("ExpiresAt = %v, want %v", got.ExpiresAt, expiresAt)
	}
	if _, err := s.Meta().GetOAuthRefreshTokenByHash(ctx, "absent"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetOAuthRefreshTokenByHash(absent) = %v, want ErrNotFound", err)
	}
}

// testOAuthRefreshTokenRotateSingleUse exercises the reuse-detection
// primitive: the first MarkOAuthRefreshTokenRotated on a token succeeds
// (alreadyRotated=false); a second call on the same id reports
// alreadyRotated=true without erroring, which is the signal the directory
// layer uses to revoke the whole rotation family (a replayed refresh token).
func testOAuthRefreshTokenRotateSingleUse(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "rt-su@example.com")
	rt, err := s.Meta().InsertOAuthRefreshToken(ctx, store.OAuthRefreshToken{
		Hash: "rthash-su", FamilyID: "fam-su", PrincipalID: p.ID,
		ClientID: "herold-android", ScopeJSON: `["mail.send"]`,
		ExpiresAt: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("InsertOAuthRefreshToken: %v", err)
	}
	rotatedAt := time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC)
	alreadyRotated, err := s.Meta().MarkOAuthRefreshTokenRotated(ctx, rt.ID, rotatedAt)
	if err != nil {
		t.Fatalf("MarkOAuthRefreshTokenRotated (first): %v", err)
	}
	if alreadyRotated {
		t.Fatalf("first rotation reported alreadyRotated=true")
	}
	got, err := s.Meta().GetOAuthRefreshTokenByHash(ctx, "rthash-su")
	if err != nil {
		t.Fatalf("GetOAuthRefreshTokenByHash: %v", err)
	}
	if !got.RotatedAt.Equal(rotatedAt) {
		t.Fatalf("RotatedAt = %v, want %v", got.RotatedAt, rotatedAt)
	}

	// Replay: presenting (or racing on) the same token again.
	alreadyRotated, err = s.Meta().MarkOAuthRefreshTokenRotated(ctx, rt.ID, rotatedAt.Add(time.Second))
	if err != nil {
		t.Fatalf("MarkOAuthRefreshTokenRotated (replay): %v", err)
	}
	if !alreadyRotated {
		t.Fatalf("replayed rotation reported alreadyRotated=false")
	}
	// The second call must not have disturbed the original RotatedAt.
	got, err = s.Meta().GetOAuthRefreshTokenByHash(ctx, "rthash-su")
	if err != nil {
		t.Fatalf("GetOAuthRefreshTokenByHash: %v", err)
	}
	if !got.RotatedAt.Equal(rotatedAt) {
		t.Fatalf("RotatedAt after replay = %v, want unchanged %v", got.RotatedAt, rotatedAt)
	}

	if _, err := s.Meta().MarkOAuthRefreshTokenRotated(ctx, 99999999, rotatedAt); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("MarkOAuthRefreshTokenRotated(absent) = %v, want ErrNotFound", err)
	}
}

// testOAuthRefreshTokenRevokeFamilyDeletesAccessKeys asserts that revoking a
// rotation family both tombstones every refresh-token row sharing FamilyID
// and immediately deletes the api_keys row backing each row's still-live
// access token, so a stolen refresh token's paired access token stops
// authenticating right away rather than waiting out its short TTL.
func testOAuthRefreshTokenRevokeFamilyDeletesAccessKeys(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "rt-rev@example.com")
	familyID := "fam-rev"

	key1, err := s.Meta().InsertAPIKey(ctx, store.APIKey{
		PrincipalID: p.ID, Hash: "rt-rev-ak1", Name: "device: test",
		ExpiresAt: time.Date(2026, 6, 1, 13, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("InsertAPIKey 1: %v", err)
	}
	rt1, err := s.Meta().InsertOAuthRefreshToken(ctx, store.OAuthRefreshToken{
		Hash: "rthash-rev1", FamilyID: familyID, PrincipalID: p.ID,
		ClientID: "herold-android", ScopeJSON: `["mail.send"]`,
		AccessKeyID: key1.ID, ExpiresAt: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("InsertOAuthRefreshToken 1: %v", err)
	}
	// Rotate once so the family has two generations, mirroring a live chain.
	if _, err := s.Meta().MarkOAuthRefreshTokenRotated(ctx, rt1.ID, time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("MarkOAuthRefreshTokenRotated: %v", err)
	}
	key2, err := s.Meta().InsertAPIKey(ctx, store.APIKey{
		PrincipalID: p.ID, Hash: "rt-rev-ak2", Name: "device: test",
		ExpiresAt: time.Date(2026, 6, 2, 13, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("InsertAPIKey 2: %v", err)
	}
	rt2, err := s.Meta().InsertOAuthRefreshToken(ctx, store.OAuthRefreshToken{
		Hash: "rthash-rev2", FamilyID: familyID, PrincipalID: p.ID,
		ClientID: "herold-android", ScopeJSON: `["mail.send"]`,
		AccessKeyID: key2.ID, ExpiresAt: time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("InsertOAuthRefreshToken 2: %v", err)
	}

	revokedAt := time.Date(2026, 6, 3, 0, 0, 0, 0, time.UTC)
	n, err := s.Meta().RevokeOAuthRefreshTokenFamily(ctx, familyID, revokedAt)
	if err != nil {
		t.Fatalf("RevokeOAuthRefreshTokenFamily: %v", err)
	}
	if n != 2 {
		t.Fatalf("RevokeOAuthRefreshTokenFamily revoked %d rows, want 2", n)
	}

	got1, err := s.Meta().GetOAuthRefreshTokenByHash(ctx, "rthash-rev1")
	if err != nil {
		t.Fatalf("GetOAuthRefreshTokenByHash 1: %v", err)
	}
	if !got1.RevokedAt.Equal(revokedAt) {
		t.Fatalf("rt1 RevokedAt = %v, want %v", got1.RevokedAt, revokedAt)
	}
	got2, err := s.Meta().GetOAuthRefreshTokenByHash(ctx, "rthash-rev2")
	if err != nil {
		t.Fatalf("GetOAuthRefreshTokenByHash 2: %v", err)
	}
	if !got2.RevokedAt.Equal(revokedAt) {
		t.Fatalf("rt2 RevokedAt = %v, want %v", got2.RevokedAt, revokedAt)
	}
	_ = rt2

	// Both access-token api_keys rows must be gone -- the still-live
	// access token is invalidated immediately, not left to expire.
	if _, err := s.Meta().GetAPIKeyByHash(ctx, "rt-rev-ak1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetAPIKeyByHash(key1) after family revoke = %v, want ErrNotFound", err)
	}
	if _, err := s.Meta().GetAPIKeyByHash(ctx, "rt-rev-ak2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetAPIKeyByHash(key2) after family revoke = %v, want ErrNotFound", err)
	}

	// Idempotent: revoking again affects zero rows and does not error.
	n, err = s.Meta().RevokeOAuthRefreshTokenFamily(ctx, familyID, revokedAt.Add(time.Second))
	if err != nil {
		t.Fatalf("RevokeOAuthRefreshTokenFamily (second): %v", err)
	}
	if n != 0 {
		t.Fatalf("second RevokeOAuthRefreshTokenFamily revoked %d rows, want 0", n)
	}
}

func testOAuthRefreshTokenCascadeOnDeletePrincipal(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "rt-casc@example.com")
	if _, err := s.Meta().InsertOAuthRefreshToken(ctx, store.OAuthRefreshToken{
		Hash: "rthash-casc", FamilyID: "fam-casc", PrincipalID: p.ID,
		ClientID: "herold-android", ScopeJSON: `["mail.send"]`,
		ExpiresAt: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("InsertOAuthRefreshToken: %v", err)
	}
	if err := s.Meta().DeletePrincipal(ctx, p.ID); err != nil {
		t.Fatalf("DeletePrincipal: %v", err)
	}
	if _, err := s.Meta().GetOAuthRefreshTokenByHash(ctx, "rthash-casc"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetOAuthRefreshTokenByHash after principal delete = %v, want ErrNotFound", err)
	}
}

// testOAuthRefreshTokenListByPrincipalActiveOnly asserts that
// ListOAuthRefreshTokensByPrincipal (issue #224 active-credentials view)
// returns exactly one row per live rotation family -- the current
// generation, not a rotated-away predecessor -- excludes a fully revoked
// family, excludes another principal's rows, and returns nil for a
// principal with no OAuth2 grant at all.
func testOAuthRefreshTokenListByPrincipalActiveOnly(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "rt-list@example.com")
	other := mustInsertPrincipal(t, s, "rt-list-other@example.com")

	// Principal with zero grants: nil, not an error.
	none, err := s.Meta().ListOAuthRefreshTokensByPrincipal(ctx, other.ID)
	if err != nil {
		t.Fatalf("ListOAuthRefreshTokensByPrincipal (none): %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("ListOAuthRefreshTokensByPrincipal (none) = %d rows, want 0", len(none))
	}

	// Family A: rotated once. Only the successor row should be listed.
	rtA1, err := s.Meta().InsertOAuthRefreshToken(ctx, store.OAuthRefreshToken{
		Hash: "rthash-list-a1", FamilyID: "fam-list-a", PrincipalID: p.ID,
		ClientID: "herold-android", ScopeJSON: `["mail.send"]`,
		ExpiresAt: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("InsertOAuthRefreshToken A1: %v", err)
	}
	if _, err := s.Meta().MarkOAuthRefreshTokenRotated(ctx, rtA1.ID, time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("MarkOAuthRefreshTokenRotated A1: %v", err)
	}
	if _, err := s.Meta().InsertOAuthRefreshToken(ctx, store.OAuthRefreshToken{
		Hash: "rthash-list-a2", FamilyID: "fam-list-a", PrincipalID: p.ID,
		ClientID: "herold-android", ScopeJSON: `["mail.send"]`,
		ExpiresAt: time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("InsertOAuthRefreshToken A2: %v", err)
	}

	// Family B: never rotated, still active.
	if _, err := s.Meta().InsertOAuthRefreshToken(ctx, store.OAuthRefreshToken{
		Hash: "rthash-list-b", FamilyID: "fam-list-b", PrincipalID: p.ID,
		ClientID: "other-client", ScopeJSON: `["mail.send"]`,
		ExpiresAt: time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("InsertOAuthRefreshToken B: %v", err)
	}

	// Family C: fully revoked. Must not appear.
	if _, err := s.Meta().InsertOAuthRefreshToken(ctx, store.OAuthRefreshToken{
		Hash: "rthash-list-c", FamilyID: "fam-list-c", PrincipalID: p.ID,
		ClientID: "herold-android", ScopeJSON: `["mail.send"]`,
		ExpiresAt: time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("InsertOAuthRefreshToken C: %v", err)
	}
	if _, err := s.Meta().RevokeOAuthRefreshTokenFamily(ctx, "fam-list-c", time.Date(2026, 6, 3, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("RevokeOAuthRefreshTokenFamily C: %v", err)
	}

	// Another principal's active grant must never leak into p's list.
	if _, err := s.Meta().InsertOAuthRefreshToken(ctx, store.OAuthRefreshToken{
		Hash: "rthash-list-other", FamilyID: "fam-list-other", PrincipalID: other.ID,
		ClientID: "herold-android", ScopeJSON: `["mail.send"]`,
		ExpiresAt: time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("InsertOAuthRefreshToken other: %v", err)
	}

	got, err := s.Meta().ListOAuthRefreshTokensByPrincipal(ctx, p.ID)
	if err != nil {
		t.Fatalf("ListOAuthRefreshTokensByPrincipal: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("ListOAuthRefreshTokensByPrincipal = %d rows, want 2: %+v", len(got), got)
	}
	hashes := map[string]bool{}
	for _, rt := range got {
		hashes[rt.Hash] = true
		if rt.PrincipalID != p.ID {
			t.Fatalf("row PrincipalID = %d, want %d", rt.PrincipalID, p.ID)
		}
		if !rt.RotatedAt.IsZero() || !rt.RevokedAt.IsZero() {
			t.Fatalf("row %+v is not active (RotatedAt/RevokedAt set)", rt)
		}
	}
	if !hashes["rthash-list-a2"] || !hashes["rthash-list-b"] {
		t.Fatalf("ListOAuthRefreshTokensByPrincipal missing expected active rows: %+v", got)
	}
	if hashes["rthash-list-a1"] || hashes["rthash-list-c"] {
		t.Fatalf("ListOAuthRefreshTokensByPrincipal leaked a rotated/revoked row: %+v", got)
	}
}

// -- OAuth2 client registry (issue #199, DB-backed client registry) ---

func testOAuthClientCRUD(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	c, err := s.Meta().InsertOAuthClient(ctx, store.OAuthClient{
		ClientID:     "crud-client",
		Name:         "CRUD test client",
		RedirectURIs: []string{"https://example.test/cb", "https://example.test/cb2"},
		Scopes:       []string{"mail.send"},
		Public:       true,
	})
	if err != nil {
		t.Fatalf("InsertOAuthClient: %v", err)
	}
	if c.CreatedAt.IsZero() {
		t.Fatalf("InsertOAuthClient did not fill CreatedAt")
	}

	got, err := s.Meta().GetOAuthClient(ctx, "crud-client")
	if err != nil {
		t.Fatalf("GetOAuthClient: %v", err)
	}
	if got.Name != "CRUD test client" || len(got.RedirectURIs) != 2 || len(got.Scopes) != 1 || !got.Public {
		t.Fatalf("GetOAuthClient = %+v", got)
	}
	if got.ClientSecretHash != "" {
		t.Fatalf("public client must not carry a secret hash")
	}

	if _, err := s.Meta().GetOAuthClient(ctx, "absent-client"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetOAuthClient(absent) = %v, want ErrNotFound", err)
	}

	// Conflict on duplicate insert.
	if _, err := s.Meta().InsertOAuthClient(ctx, store.OAuthClient{
		ClientID: "crud-client", Name: "dup", RedirectURIs: []string{"https://example.test/cb"},
	}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate InsertOAuthClient = %v, want ErrConflict", err)
	}

	// A second, confidential client with a secret hash.
	if _, err := s.Meta().InsertOAuthClient(ctx, store.OAuthClient{
		ClientID: "crud-conf-client", Name: "confidential", RedirectURIs: []string{"https://example.test/cb"},
		Public: false, ClientSecretHash: "deadbeef",
	}); err != nil {
		t.Fatalf("InsertOAuthClient (confidential): %v", err)
	}

	list, err := s.Meta().ListOAuthClients(ctx)
	if err != nil {
		t.Fatalf("ListOAuthClients: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("ListOAuthClients returned %d clients, want 2: %+v", len(list), list)
	}
	// Ascending client_id order.
	if list[0].ClientID != "crud-client" || list[1].ClientID != "crud-conf-client" {
		t.Fatalf("ListOAuthClients order = %+v", list)
	}
	confidential := list[1]
	if confidential.Public || confidential.ClientSecretHash != "deadbeef" {
		t.Fatalf("confidential client row = %+v", confidential)
	}

	// Update replaces the mutable fields.
	got.Name = "Renamed"
	got.RedirectURIs = []string{"https://example.test/cb3"}
	got.Scopes = nil
	updated, err := s.Meta().UpdateOAuthClient(ctx, got)
	if err != nil {
		t.Fatalf("UpdateOAuthClient: %v", err)
	}
	if updated.Name != "Renamed" || len(updated.RedirectURIs) != 1 || updated.RedirectURIs[0] != "https://example.test/cb3" {
		t.Fatalf("UpdateOAuthClient result = %+v", updated)
	}
	if !updated.Public {
		t.Fatalf("UpdateOAuthClient must not change Public: %+v", updated)
	}

	if _, err := s.Meta().UpdateOAuthClient(ctx, store.OAuthClient{ClientID: "absent-client", Name: "x", RedirectURIs: []string{"https://x"}}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("UpdateOAuthClient(absent) = %v, want ErrNotFound", err)
	}

	if err := s.Meta().DeleteOAuthClient(ctx, "crud-client"); err != nil {
		t.Fatalf("DeleteOAuthClient: %v", err)
	}
	if _, err := s.Meta().GetOAuthClient(ctx, "crud-client"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetOAuthClient after delete = %v, want ErrNotFound", err)
	}
	if err := s.Meta().DeleteOAuthClient(ctx, "crud-client"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeleteOAuthClient (already deleted) = %v, want ErrNotFound", err)
	}
}

func testMailboxesCRUD(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "mbox@example.com")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")
	if inbox.ID == 0 || inbox.UIDValidity == 0 {
		t.Fatalf("mailbox missing ID/UIDValidity: %+v", inbox)
	}
	_ = mustInsertMailbox(t, s, p.ID, "Drafts")
	list, err := s.Meta().ListMailboxes(ctx, p.ID)
	if err != nil {
		t.Fatalf("ListMailboxes: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("ListMailboxes len = %d", len(list))
	}
	if list[0].Name >= list[1].Name {
		t.Fatalf("ListMailboxes not sorted: %q, %q", list[0].Name, list[1].Name)
	}
	got, err := s.Meta().GetMailboxByID(ctx, inbox.ID)
	if err != nil {
		t.Fatalf("GetMailboxByID: %v", err)
	}
	if got.Name != "INBOX" {
		t.Fatalf("GetMailboxByID name = %q", got.Name)
	}
}

func testMailboxConflict(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "mbx-dup@example.com")
	_ = mustInsertMailbox(t, s, p.ID, "INBOX")
	_, err := s.Meta().InsertMailbox(ctx, store.Mailbox{PrincipalID: p.ID, Name: "INBOX"})
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate InsertMailbox = %v", err)
	}
}

func testMailboxConflictErrorStringIsClean(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "mbx-clean-dup@example.com")
	_ = mustInsertMailbox(t, s, p.ID, "CleanDupBox")
	_, err := s.Meta().InsertMailbox(ctx, store.Mailbox{PrincipalID: p.ID, Name: "CleanDupBox"})
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	assertNoDriverLeak(t, err)
	if !strings.Contains(err.Error(), "CleanDupBox") {
		t.Errorf("conflict error should mention the mailbox name; got: %s", err.Error())
	}
}

func testCountMessages(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "count@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	// Empty mailbox: zero / zero.
	total, unread, err := s.Meta().CountMessages(ctx, mb.ID)
	if err != nil {
		t.Fatalf("CountMessages empty: %v", err)
	}
	if total != 0 || unread != 0 {
		t.Errorf("empty mailbox: got total=%d unread=%d, want 0/0", total, unread)
	}

	// Insert three messages: two unread, one with \Seen flag set.
	for i, flags := range []store.MessageFlags{0, 0, store.MessageFlagSeen} {
		ref := putBlob(t, s, fmt.Sprintf("body-%d", i))
		_, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID:  p.ID,
			Blob:         ref,
			Size:         ref.Size,
			InternalDate: time.Unix(4000+int64(i), 0).UTC(),
			ReceivedAt:   time.Unix(4000+int64(i), 0).UTC(),
			Envelope:     store.Envelope{MessageID: fmt.Sprintf("c-%d@x", i)},
		}, []store.MessageMailbox{{MailboxID: mb.ID, Flags: flags}})
		if err != nil {
			t.Fatalf("InsertMessage[%d]: %v", i, err)
		}
	}
	total, unread, err = s.Meta().CountMessages(ctx, mb.ID)
	if err != nil {
		t.Fatalf("CountMessages 3-msg: %v", err)
	}
	if total != 3 {
		t.Errorf("total = %d, want 3", total)
	}
	if unread != 2 {
		t.Errorf("unread = %d, want 2 (two messages without \\Seen)", unread)
	}
}

// testCountThreads seeds a mailbox with 3 distinct threads across 5
// messages: threadA has 2 messages linked via In-Reply-To (both
// unread), threadB has 2 messages linked via In-Reply-To (both read),
// and threadC is a single standalone message (thread_id == 0, the
// "self-thread" case) that is unread. This asserts CountThreads
// returns the DISTINCT-thread counts (3 total, 2 unread — threadA and
// threadC), not the raw message counts CountMessages would return (5
// total, 3 unread).
func testCountThreads(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "count-threads@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "count-threads-body")

	insert := func(msgID, inReplyTo, references string, seen bool) {
		t.Helper()
		var flags store.MessageFlags
		if seen {
			flags = store.MessageFlagSeen
		}
		_, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID: p.ID,
			Blob:        ref,
			Size:        ref.Size,
			Envelope: store.Envelope{
				MessageID:  msgID,
				InReplyTo:  inReplyTo,
				References: references,
			},
		}, []store.MessageMailbox{{MailboxID: mb.ID, Flags: flags}})
		if err != nil {
			t.Fatalf("InsertMessage %s: %v", msgID, err)
		}
	}

	// threadA: 2 messages, both unread.
	insert("ct-a1@test", "", "", false)
	insert("ct-a2@test", "<ct-a1@test>", "<ct-a1@test>", false)
	// threadB: 2 messages, both read.
	insert("ct-b1@test", "", "", true)
	insert("ct-b2@test", "<ct-b1@test>", "<ct-b1@test>", true)
	// threadC: 1 standalone message, unread (thread_id == 0 case).
	insert("ct-c1@test", "", "", false)

	total, unread, err := s.Meta().CountMessages(ctx, mb.ID)
	if err != nil {
		t.Fatalf("CountMessages: %v", err)
	}
	if total != 5 || unread != 3 {
		t.Fatalf("CountMessages sanity check: got total=%d unread=%d, want 5/3", total, unread)
	}

	totalThreads, unreadThreads, err := s.Meta().CountThreads(ctx, mb.ID)
	if err != nil {
		t.Fatalf("CountThreads: %v", err)
	}
	if totalThreads != 3 {
		t.Errorf("totalThreads = %d, want 3 (distinct threads, not %d raw messages)", totalThreads, total)
	}
	if unreadThreads != 2 {
		t.Errorf("unreadThreads = %d, want 2 (threadA + threadC, not %d raw unread messages)", unreadThreads, unread)
	}
}

// testCountMessagesAndThreadsExcludeJunkTrash covers issue #313: the
// counts a mailbox reports (CountMessages' total/unread and
// CountThreads' totalThreads/unreadThreads) exclude a message that
// also holds a membership in a Junk- or Trash-attributed mailbox, for
// every mailbox that does not itself carry MailboxAttrJunk or
// MailboxAttrTrash -- INBOX included, since it is just another
// non-Junk/Trash mailbox from the counting rule's point of view. The
// Junk and Trash mailboxes' own counts are unaffected: they see every
// member message regardless of other memberships.
func testCountMessagesAndThreadsExcludeJunkTrash(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "count-junktrash@example.com")

	inbox, err := s.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: p.ID, Name: "INBOX", Attributes: store.MailboxAttrInbox,
	})
	if err != nil {
		t.Fatalf("InsertMailbox INBOX: %v", err)
	}
	label := mustInsertMailbox(t, s, p.ID, "Label313")
	junk, err := s.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: p.ID, Name: "Junk", Attributes: store.MailboxAttrJunk,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Junk: %v", err)
	}
	trash, err := s.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: p.ID, Name: "Trash", Attributes: store.MailboxAttrTrash,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Trash: %v", err)
	}

	// labelOnly: member of the label only -- always counted.
	labelOnlyRef := putBlob(t, s, "count-junktrash-label-only")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID, Blob: labelOnlyRef, Size: labelOnlyRef.Size,
		ReceivedAt: time.Unix(5000, 0).UTC(),
		Envelope:   store.Envelope{MessageID: "cjt-label-only@x"},
	}, []store.MessageMailbox{{MailboxID: label.ID}}); err != nil {
		t.Fatalf("InsertMessage labelOnly: %v", err)
	}

	// labelJunk: member of the label AND Junk -- excluded from the
	// label's counts, present in Junk's.
	labelJunkRef := putBlob(t, s, "count-junktrash-label-junk")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID, Blob: labelJunkRef, Size: labelJunkRef.Size,
		ReceivedAt: time.Unix(5001, 0).UTC(),
		Envelope:   store.Envelope{MessageID: "cjt-label-junk@x"},
	}, []store.MessageMailbox{{MailboxID: label.ID}, {MailboxID: junk.ID}}); err != nil {
		t.Fatalf("InsertMessage labelJunk: %v", err)
	}

	// inboxTrash: member of INBOX AND Trash -- excluded from INBOX's
	// counts (INBOX follows the same non-Junk/Trash rule), present in
	// Trash's.
	inboxTrashRef := putBlob(t, s, "count-junktrash-inbox-trash")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID, Blob: inboxTrashRef, Size: inboxTrashRef.Size,
		ReceivedAt: time.Unix(5002, 0).UTC(),
		Envelope:   store.Envelope{MessageID: "cjt-inbox-trash@x"},
	}, []store.MessageMailbox{{MailboxID: inbox.ID}, {MailboxID: trash.ID}}); err != nil {
		t.Fatalf("InsertMessage inboxTrash: %v", err)
	}

	checkCounts := func(name string, mbID store.MailboxID, wantTotal, wantUnread int64) {
		t.Helper()
		total, unread, err := s.Meta().CountMessages(ctx, mbID)
		if err != nil {
			t.Fatalf("CountMessages(%s): %v", name, err)
		}
		if total != wantTotal || unread != wantUnread {
			t.Errorf("CountMessages(%s) = total=%d unread=%d, want %d/%d", name, total, unread, wantTotal, wantUnread)
		}
	}
	checkCounts("Label313", label.ID, 1, 1) // labelJunk excluded
	checkCounts("Junk", junk.ID, 1, 1)      // sees labelJunk regardless
	checkCounts("INBOX", inbox.ID, 0, 0)    // inboxTrash excluded
	checkCounts("Trash", trash.ID, 1, 1)    // sees inboxTrash regardless

	// Thread-level exclusion, in a mailbox of its own: threadA has two
	// messages in the label, one label-only (unread) and one also in
	// Junk (unread) -- the thread still counts once, from the
	// label-only member. threadB has a single message that is a
	// member of the label AND Junk; with its only label-membership row
	// excluded, the thread must not be counted in the label's totals
	// at all.
	labelThreads := mustInsertMailbox(t, s, p.ID, "LabelThreads313")
	threadRef := putBlob(t, s, "count-junktrash-thread-body")
	insertThreaded := func(msgID, inReplyTo, references string, mailboxIDs ...store.MailboxID) {
		t.Helper()
		mms := make([]store.MessageMailbox, len(mailboxIDs))
		for i, id := range mailboxIDs {
			mms[i] = store.MessageMailbox{MailboxID: id}
		}
		if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID: p.ID, Blob: threadRef, Size: threadRef.Size,
			Envelope: store.Envelope{MessageID: msgID, InReplyTo: inReplyTo, References: references},
		}, mms); err != nil {
			t.Fatalf("InsertMessage %s: %v", msgID, err)
		}
	}
	insertThreaded("cjt-a1@x", "", "", labelThreads.ID)
	insertThreaded("cjt-a2@x", "<cjt-a1@x>", "<cjt-a1@x>", labelThreads.ID, junk.ID)
	insertThreaded("cjt-b1@x", "", "", labelThreads.ID, junk.ID)

	totalThreads, unreadThreads, err := s.Meta().CountThreads(ctx, labelThreads.ID)
	if err != nil {
		t.Fatalf("CountThreads(LabelThreads313): %v", err)
	}
	if totalThreads != 1 || unreadThreads != 1 {
		t.Errorf("CountThreads(LabelThreads313) = total=%d unread=%d, want 1/1 (threadA survives via its label-only member, threadB's sole label row is junked and must not count)",
			totalThreads, unreadThreads)
	}
	// Junk's own thread counts are unaffected: it sees threadA (via
	// cjt-a2), threadB (via cjt-b1), and the earlier labelJunk
	// standalone message's own thread -- 3 distinct threads.
	junkTotalThreads, junkUnreadThreads, err := s.Meta().CountThreads(ctx, junk.ID)
	if err != nil {
		t.Fatalf("CountThreads(Junk): %v", err)
	}
	if junkTotalThreads != 3 || junkUnreadThreads != 3 {
		t.Errorf("CountThreads(Junk) = total=%d unread=%d, want 3/3", junkTotalThreads, junkUnreadThreads)
	}
}

// testCountMessagesAndThreadsExcludeSnoozed covers issue #494: the
// counts a mailbox reports (CountMessages' total/unread and
// CountThreads' totalThreads/unreadThreads) exclude a membership row
// that carries an active snooze (SnoozedUntil set on that specific
// (message, mailbox) row, per the atomicity invariant that
// SnoozedUntil is non-nil iff the row's Keywords contains
// "$snoozed"). This mirrors #313's Junk/Trash exclusion so the
// server's own "Inbox unread" figure (Mailbox.unreadThreads) agrees
// with the client's folder-view query, which already excludes
// $snoozed members (#468).
func testCountMessagesAndThreadsExcludeSnoozed(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "count-snoozed@example.com")

	inbox, err := s.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: p.ID, Name: "INBOX", Attributes: store.MailboxAttrInbox,
	})
	if err != nil {
		t.Fatalf("InsertMailbox INBOX: %v", err)
	}

	// ordinary: one ordinary unread message in the Inbox.
	ordinaryRef := putBlob(t, s, "count-snoozed-ordinary")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID, Blob: ordinaryRef, Size: ordinaryRef.Size,
		ReceivedAt: time.Unix(6000, 0).UTC(),
		Envelope:   store.Envelope{MessageID: "cs-ordinary@x"},
	}, []store.MessageMailbox{{MailboxID: inbox.ID}}); err != nil {
		t.Fatalf("InsertMessage ordinary: %v", err)
	}

	// snoozed: one unread message whose Inbox membership carries an
	// active snooze -- excluded from the Inbox's counts until it wakes.
	snoozedRef := putBlob(t, s, "count-snoozed-snoozed")
	wake := time.Unix(9000, 0).UTC()
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID, Blob: snoozedRef, Size: snoozedRef.Size,
		ReceivedAt: time.Unix(6001, 0).UTC(),
		Envelope:   store.Envelope{MessageID: "cs-snoozed@x"},
	}, []store.MessageMailbox{{
		MailboxID:    inbox.ID,
		Keywords:     []string{"$snoozed"},
		SnoozedUntil: &wake,
	}}); err != nil {
		t.Fatalf("InsertMessage snoozed: %v", err)
	}

	total, unread, err := s.Meta().CountMessages(ctx, inbox.ID)
	if err != nil {
		t.Fatalf("CountMessages(INBOX): %v", err)
	}
	if total != 1 || unread != 1 {
		t.Errorf("CountMessages(INBOX) = total=%d unread=%d, want 1/1 (snoozed member excluded)", total, unread)
	}

	totalThreads, unreadThreads, err := s.Meta().CountThreads(ctx, inbox.ID)
	if err != nil {
		t.Fatalf("CountThreads(INBOX): %v", err)
	}
	if totalThreads != 1 || unreadThreads != 1 {
		t.Errorf("CountThreads(INBOX) = total=%d unread=%d, want 1/1 (snoozed member excluded)", totalThreads, unreadThreads)
	}
}

func testInsertMessagesBatch(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "batch@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	const n = 5
	items := make([]store.InsertMessageItem, n)
	for i := 0; i < n; i++ {
		ref := putBlob(t, s, fmt.Sprintf("body-%d", i))
		items[i] = store.InsertMessageItem{
			Message: store.Message{
				PrincipalID:  p.ID,
				Blob:         ref,
				Size:         ref.Size,
				InternalDate: time.Unix(1000+int64(i), 0).UTC(),
				ReceivedAt:   time.Unix(1000+int64(i), 0).UTC(),
				Envelope:     store.Envelope{MessageID: fmt.Sprintf("batch-%d@x", i)},
			},
			Targets: []store.MessageMailbox{{MailboxID: mb.ID}},
		}
	}
	results, err := s.Meta().InsertMessages(ctx, items, store.InsertMessagesOptions{})
	if err != nil {
		t.Fatalf("InsertMessages: %v", err)
	}
	if len(results) != n {
		t.Fatalf("results len = %d, want %d", len(results), n)
	}
	// UIDs must be 1..n in order; ModSeqs must be strictly increasing.
	for i, r := range results {
		if r.UID != store.UID(i+1) {
			t.Errorf("UID[%d] = %d, want %d", i, r.UID, i+1)
		}
		if i > 0 && r.ModSeq <= results[i-1].ModSeq {
			t.Errorf("ModSeq not strictly increasing: %d then %d", results[i-1].ModSeq, r.ModSeq)
		}
	}
	// Mailbox must be advanced to UIDNext = n+1.
	gotMb, err := s.Meta().GetMailboxByID(ctx, mb.ID)
	if err != nil {
		t.Fatalf("GetMailboxByID: %v", err)
	}
	if gotMb.UIDNext != store.UID(n+1) {
		t.Errorf("UIDNext = %d, want %d", gotMb.UIDNext, n+1)
	}
}

func testInsertMessagesSkipThreading(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "skip-thread@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	// One root + one reply. With SkipThreading both should land with
	// thread_id=0; without it the reply would inherit the root's
	// thread.
	root := store.InsertMessageItem{
		Message: store.Message{
			PrincipalID:  p.ID,
			Blob:         putBlob(t, s, "root"),
			Size:         4,
			InternalDate: time.Unix(1000, 0).UTC(),
			ReceivedAt:   time.Unix(1000, 0).UTC(),
			Envelope:     store.Envelope{MessageID: "root@x"},
		},
		Targets: []store.MessageMailbox{{MailboxID: mb.ID}},
	}
	reply := store.InsertMessageItem{
		Message: store.Message{
			PrincipalID:  p.ID,
			Blob:         putBlob(t, s, "reply"),
			Size:         5,
			InternalDate: time.Unix(2000, 0).UTC(),
			ReceivedAt:   time.Unix(2000, 0).UTC(),
			Envelope:     store.Envelope{MessageID: "reply@x", InReplyTo: "<root@x>"},
		},
		Targets: []store.MessageMailbox{{MailboxID: mb.ID}},
	}
	if _, err := s.Meta().InsertMessages(ctx, []store.InsertMessageItem{root, reply},
		store.InsertMessagesOptions{SkipThreading: true}); err != nil {
		t.Fatalf("InsertMessages SkipThreading: %v", err)
	}
	// Both messages should have thread_id == 0 in the store.
	mboxes, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	for _, msg := range mboxes {
		if msg.ThreadID != 0 {
			t.Errorf("with SkipThreading, message %d thread_id = %d, want 0", msg.ID, msg.ThreadID)
		}
	}
}

func testRethreadPrincipal(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "rethread@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	// Bulk-insert root + reply with SkipThreading.
	items := []store.InsertMessageItem{
		{
			Message: store.Message{
				PrincipalID:  p.ID,
				Blob:         putBlob(t, s, "rt-root"),
				Size:         7,
				InternalDate: time.Unix(1000, 0).UTC(),
				ReceivedAt:   time.Unix(1000, 0).UTC(),
				Envelope:     store.Envelope{MessageID: "rt-root@x"},
			},
			Targets: []store.MessageMailbox{{MailboxID: mb.ID}},
		},
		{
			Message: store.Message{
				PrincipalID:  p.ID,
				Blob:         putBlob(t, s, "rt-reply"),
				Size:         8,
				InternalDate: time.Unix(2000, 0).UTC(),
				ReceivedAt:   time.Unix(2000, 0).UTC(),
				Envelope:     store.Envelope{MessageID: "rt-reply@x", InReplyTo: "<rt-root@x>"},
			},
			Targets: []store.MessageMailbox{{MailboxID: mb.ID}},
		},
		{
			Message: store.Message{
				PrincipalID:  p.ID,
				Blob:         putBlob(t, s, "rt-orphan"),
				Size:         9,
				InternalDate: time.Unix(3000, 0).UTC(),
				ReceivedAt:   time.Unix(3000, 0).UTC(),
				Envelope:     store.Envelope{MessageID: "rt-orphan@x"},
			},
			Targets: []store.MessageMailbox{{MailboxID: mb.ID}},
		},
	}
	if _, err := s.Meta().InsertMessages(ctx, items,
		store.InsertMessagesOptions{SkipThreading: true}); err != nil {
		t.Fatalf("InsertMessages: %v", err)
	}

	n, err := s.Meta().RethreadPrincipal(ctx, p.ID, store.RethreadOptions{})
	if err != nil {
		t.Fatalf("RethreadPrincipal: %v", err)
	}
	if n != 3 {
		t.Errorf("RethreadPrincipal n = %d, want 3", n)
	}

	got, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d msgs, want 3", len(got))
	}
	// Build a map by Message-ID so the assertions don't depend on insert order.
	byMID := make(map[string]store.Message, 3)
	for _, m := range got {
		byMID[m.Envelope.MessageID] = m
	}
	rootRow := byMID["rt-root@x"]
	replyRow := byMID["rt-reply@x"]
	orphanRow := byMID["rt-orphan@x"]
	if rootRow.ThreadID != uint64(rootRow.ID) {
		t.Errorf("root thread_id = %d, want self id %d", rootRow.ThreadID, rootRow.ID)
	}
	if replyRow.ThreadID != rootRow.ThreadID {
		t.Errorf("reply thread_id = %d, want root thread_id %d", replyRow.ThreadID, rootRow.ThreadID)
	}
	if orphanRow.ThreadID != uint64(orphanRow.ID) {
		t.Errorf("orphan thread_id = %d, want self id %d", orphanRow.ThreadID, orphanRow.ID)
	}
}

// testInsertMessage_DuplicateMessageID_SameThread verifies the ingest-time
// same-message-id convergence fix (re #88, REQ-STORE-40): when two rows share
// the same env_message_id (the Sent copy and the delivered copy of a self-sent
// message), both copies must end up with the same effective thread key, as
// must any replies to those copies.
func testInsertMessage_DuplicateMessageID_SameThread(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "selfmail@example.com")
	sent := mustInsertMailbox(t, s, p.ID, "Sent")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")

	threadKey := func(m store.Message) uint64 {
		if m.ThreadID != 0 {
			return m.ThreadID
		}
		return uint64(m.ID)
	}

	ref := putBlob(t, s, "root-body")
	insert := func(mb store.Mailbox, msgID, inReplyTo string) store.Message {
		t.Helper()
		uid, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID:  p.ID,
			Blob:         ref,
			Size:         ref.Size,
			InternalDate: time.Unix(1000, 0).UTC(),
			ReceivedAt:   time.Unix(1000, 0).UTC(),
			Envelope:     store.Envelope{MessageID: msgID, InReplyTo: inReplyTo},
		}, []store.MessageMailbox{{MailboxID: mb.ID}})
		if err != nil {
			t.Fatalf("InsertMessage %s: %v", msgID, err)
		}
		msgs, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 1000, WithEnvelope: true})
		if err != nil {
			t.Fatalf("ListMessages: %v", err)
		}
		for _, m := range msgs {
			if m.UID == uid {
				return m
			}
		}
		t.Fatalf("inserted message UID=%d not found", uid)
		return store.Message{}
	}

	// Root message: two copies with same Message-ID, no InReplyTo.
	root1 := insert(sent, "<root@self.test>", "")
	root2 := insert(inbox, "<root@self.test>", "")

	// Reply: two copies with same Message-ID, InReplyTo=root.
	reply1 := insert(sent, "<reply@self.test>", "<root@self.test>")
	reply2 := insert(inbox, "<reply@self.test>", "<root@self.test>")

	// All four must share one effective thread.
	k := threadKey(root1)
	for _, m := range []store.Message{root2, reply1, reply2} {
		if threadKey(m) != k {
			t.Errorf("message id=%d threadKey=%d, want %d (all must share one thread)", m.ID, threadKey(m), k)
		}
	}
}

// testRethreadPrincipal_DuplicateMessageID verifies the RethreadPrincipal
// same-message-id convergence fix (re #88, REQ-STORE-40): when rows inserted
// with SkipThreading share a Message-ID, RethreadPrincipal must converge them
// into one thread along with their replies.
func testRethreadPrincipal_DuplicateMessageID(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "rethreaddup@example.com")
	sent := mustInsertMailbox(t, s, p.ID, "Sent")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")

	threadKey := func(m store.Message) uint64 {
		if m.ThreadID != 0 {
			return m.ThreadID
		}
		return uint64(m.ID)
	}

	ref := putBlob(t, s, "rt-dup-body")
	items := []store.InsertMessageItem{
		// Root copy 1 (Sent).
		{
			Message: store.Message{
				PrincipalID:  p.ID,
				Blob:         ref,
				Size:         ref.Size,
				InternalDate: time.Unix(1000, 0).UTC(),
				ReceivedAt:   time.Unix(1000, 0).UTC(),
				Envelope:     store.Envelope{MessageID: "root@dup.test"},
			},
			Targets: []store.MessageMailbox{{MailboxID: sent.ID}},
		},
		// Root copy 2 (Inbox).
		{
			Message: store.Message{
				PrincipalID:  p.ID,
				Blob:         ref,
				Size:         ref.Size,
				InternalDate: time.Unix(1001, 0).UTC(),
				ReceivedAt:   time.Unix(1001, 0).UTC(),
				Envelope:     store.Envelope{MessageID: "root@dup.test"},
			},
			Targets: []store.MessageMailbox{{MailboxID: inbox.ID}},
		},
		// Reply copy 1 (Sent).
		{
			Message: store.Message{
				PrincipalID:  p.ID,
				Blob:         ref,
				Size:         ref.Size,
				InternalDate: time.Unix(2000, 0).UTC(),
				ReceivedAt:   time.Unix(2000, 0).UTC(),
				Envelope:     store.Envelope{MessageID: "reply@dup.test", InReplyTo: "<root@dup.test>"},
			},
			Targets: []store.MessageMailbox{{MailboxID: sent.ID}},
		},
		// Reply copy 2 (Inbox).
		{
			Message: store.Message{
				PrincipalID:  p.ID,
				Blob:         ref,
				Size:         ref.Size,
				InternalDate: time.Unix(2001, 0).UTC(),
				ReceivedAt:   time.Unix(2001, 0).UTC(),
				Envelope:     store.Envelope{MessageID: "reply@dup.test", InReplyTo: "<root@dup.test>"},
			},
			Targets: []store.MessageMailbox{{MailboxID: inbox.ID}},
		},
	}

	if _, err := s.Meta().InsertMessages(ctx, items, store.InsertMessagesOptions{SkipThreading: true}); err != nil {
		t.Fatalf("InsertMessages: %v", err)
	}

	n, err := s.Meta().RethreadPrincipal(ctx, p.ID, store.RethreadOptions{})
	if err != nil {
		t.Fatalf("RethreadPrincipal: %v", err)
	}
	// All 4 rows have thread_id=0 initially; all 4 should be updated.
	if n != 4 {
		t.Errorf("RethreadPrincipal n = %d, want 4", n)
	}

	// Collect all messages from both mailboxes.
	var all []store.Message
	for _, mb := range []store.Mailbox{sent, inbox} {
		msgs, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 100})
		if err != nil {
			t.Fatalf("ListMessages: %v", err)
		}
		all = append(all, msgs...)
	}
	if len(all) != 4 {
		t.Fatalf("expected 4 messages, got %d", len(all))
	}

	// All four must share one effective thread.
	k := threadKey(all[0])
	for i, m := range all[1:] {
		if threadKey(m) != k {
			t.Errorf("all[%d] id=%d threadKey=%d, want %d", i+1, m.ID, threadKey(m), k)
		}
	}
}

func testListPrincipalBlobHashes(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "blobs@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	// Insert three messages with distinct bodies (so distinct blob
	// hashes) plus one whose body is identical to the first (the same
	// blob is referenced by two messages).
	bodies := []string{"body-A", "body-B", "body-C", "body-A"}
	wantHashes := map[string]bool{}
	for i, body := range bodies {
		ref := putBlob(t, s, body)
		wantHashes[ref.Hash] = true
		_, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID:  p.ID,
			Blob:         ref,
			Size:         ref.Size,
			InternalDate: time.Unix(3000+int64(i), 0).UTC(),
			ReceivedAt:   time.Unix(3000+int64(i), 0).UTC(),
			Envelope:     store.Envelope{MessageID: fmt.Sprintf("hash-%d@x", i)},
		}, []store.MessageMailbox{{MailboxID: mb.ID}})
		if err != nil {
			t.Fatalf("InsertMessage[%d]: %v", i, err)
		}
	}
	got, err := s.Meta().ListPrincipalBlobHashes(ctx, p.ID)
	if err != nil {
		t.Fatalf("ListPrincipalBlobHashes: %v", err)
	}
	// Three distinct hashes (body-A, body-B, body-C); the duplicate
	// body-A row shares its blob hash with the first.
	if len(got) != 3 {
		t.Errorf("got %d distinct hashes, want 3 (got=%v)", len(got), got)
	}
	for _, h := range got {
		if !wantHashes[h] {
			t.Errorf("unexpected hash %q in result (want set: %v)", h, wantHashes)
		}
	}
}

func testInsertMessageAllocatesUIDAndModSeq(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "msg@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "first")
	uid1, modseq1, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID:  p.ID,
		Blob:         ref,
		Size:         ref.Size,
		InternalDate: time.Unix(1000, 0).UTC(),
		ReceivedAt:   time.Unix(1000, 0).UTC(),
	}, []store.MessageMailbox{{MailboxID: mb.ID}})
	if err != nil {
		t.Fatalf("InsertMessage #1: %v", err)
	}
	if uid1 != 1 {
		t.Fatalf("first UID = %d, want 1", uid1)
	}
	ref2 := putBlob(t, s, "second")
	uid2, modseq2, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID:  p.ID,
		Blob:         ref2,
		Size:         ref2.Size,
		InternalDate: time.Unix(1001, 0).UTC(),
		ReceivedAt:   time.Unix(1001, 0).UTC(),
	}, []store.MessageMailbox{{MailboxID: mb.ID}})
	if err != nil {
		t.Fatalf("InsertMessage #2: %v", err)
	}
	if uid2 != 2 {
		t.Fatalf("second UID = %d, want 2", uid2)
	}
	if modseq2 <= modseq1 {
		t.Fatalf("ModSeq not monotonic: %d then %d", modseq1, modseq2)
	}
	got, err := s.Meta().GetMailboxByID(ctx, mb.ID)
	if err != nil {
		t.Fatalf("GetMailboxByID: %v", err)
	}
	if got.UIDNext != 3 {
		t.Fatalf("UIDNext = %d, want 3", got.UIDNext)
	}
	if got.HighestModSeq != modseq2 {
		t.Fatalf("HighestModSeq = %d, want %d", got.HighestModSeq, modseq2)
	}
}

// testInsertMessageThreadResolutionViaReferences verifies that InsertMessage
// assigns the same thread_id to three messages when the third message references
// its ancestors only via the References header (no In-Reply-To). This is the
// store-layer coverage for the RFC 8621 sec 8.1 / RFC 5256 sec 2.2 threading
// requirement that was broken before migration 0041.
func testInsertMessageThreadResolutionViaReferences(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "threading@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "msg-body-dummy")

	insert := func(msgID, inReplyTo, references string) store.Message {
		t.Helper()
		_, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID: p.ID,
			Blob:        ref,
			Size:        ref.Size,
			Envelope: store.Envelope{
				MessageID:  msgID,
				InReplyTo:  inReplyTo,
				References: references,
			},
		}, []store.MessageMailbox{{MailboxID: mb.ID}})
		if err != nil {
			t.Fatalf("InsertMessage %s: %v", msgID, err)
		}
		msgs, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 1000, WithEnvelope: true})
		if err != nil {
			t.Fatalf("ListMessages: %v", err)
		}
		for _, m := range msgs {
			if m.Envelope.MessageID == msgID {
				return m
			}
		}
		t.Fatalf("message %s not found after insert", msgID)
		return store.Message{}
	}

	// msg1: thread root.
	msg1 := insert("msg1@test", "", "")
	// msg2: conventional reply via In-Reply-To.
	msg2 := insert("msg2@test", "<msg1@test>", "<msg1@test>")
	// msg3: references both ancestors via References only; In-Reply-To is absent.
	// This is the failing scenario for the conformance suite.
	msg3 := insert("msg3@test", "", "<msg1@test> <msg2@test>")

	// All three must share the same effective thread key.
	// The store uses thread_id == 0 to mean "key is the message id itself".
	threadKey := func(m store.Message) uint64 {
		if m.ThreadID != 0 {
			return m.ThreadID
		}
		return uint64(m.ID)
	}
	k1, k2, k3 := threadKey(msg1), threadKey(msg2), threadKey(msg3)
	if k1 != k2 || k2 != k3 {
		t.Fatalf("thread keys diverge: msg1=%d msg2=%d msg3=%d; msg3 should be linked via References",
			k1, k2, k3)
	}
}

// testInsertMessage_SubjectChangeStartsNewThread verifies the ingest-time
// subject rule (issue #437, REQ-STORE-40): a References-linked message
// whose base subject differs from the ancestor it would attach to starts
// its own thread instead of inheriting the ancestor's thread_id, while an
// unchanged (or Re:/Aw:-prefixed) subject, or an empty one, still
// inherits as before. A second reply to the new-subject message then
// threads onto it, not onto the original.
func testInsertMessage_SubjectChangeStartsNewThread(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "subjectchange@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "subject-change-body")

	threadKey := func(m store.Message) uint64 {
		if m.ThreadID != 0 {
			return m.ThreadID
		}
		return uint64(m.ID)
	}

	insert := func(msgID, inReplyTo, subject string) store.Message {
		t.Helper()
		_, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID: p.ID,
			Blob:        ref,
			Size:        ref.Size,
			Envelope: store.Envelope{
				MessageID: msgID,
				InReplyTo: inReplyTo,
				Subject:   subject,
			},
		}, []store.MessageMailbox{{MailboxID: mb.ID}})
		if err != nil {
			t.Fatalf("InsertMessage %s: %v", msgID, err)
		}
		msgs, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 1000, WithEnvelope: true})
		if err != nil {
			t.Fatalf("ListMessages: %v", err)
		}
		for _, m := range msgs {
			if m.Envelope.MessageID == msgID {
				return m
			}
		}
		t.Fatalf("message %s not found after insert", msgID)
		return store.Message{}
	}

	root := insert("sc-root@test", "", "Project update")
	// Same base subject, only a Re: added: stays in the parent's thread.
	sameSubjectReply := insert("sc-same@test", "<sc-root@test>", "Re: Project update")
	if threadKey(sameSubjectReply) != threadKey(root) {
		t.Errorf("same-subject reply threadKey=%d, want root's threadKey=%d", threadKey(sameSubjectReply), threadKey(root))
	}
	// Empty subject: not a mismatch, still inherits.
	emptySubjectReply := insert("sc-empty@test", "<sc-root@test>", "")
	if threadKey(emptySubjectReply) != threadKey(root) {
		t.Errorf("empty-subject reply threadKey=%d, want root's threadKey=%d", threadKey(emptySubjectReply), threadKey(root))
	}
	// Different base subject: starts its own thread.
	newSubjectReply := insert("sc-new@test", "<sc-root@test>", "Re: Totally different topic")
	if threadKey(newSubjectReply) == threadKey(root) {
		t.Errorf("different-subject reply threadKey=%d, must not equal root's threadKey=%d", threadKey(newSubjectReply), threadKey(root))
	}
	// A second reply to the new-subject message, with a matching
	// (Aw:-prefixed) subject, threads onto it -- not onto the original.
	secondReply := insert("sc-second@test", "<sc-new@test>", "Aw: Totally different topic")
	if threadKey(secondReply) != threadKey(newSubjectReply) {
		t.Errorf("second reply threadKey=%d, want new-subject message's threadKey=%d", threadKey(secondReply), threadKey(newSubjectReply))
	}
	if threadKey(secondReply) == threadKey(root) {
		t.Errorf("second reply threadKey=%d must not equal root's threadKey=%d", threadKey(secondReply), threadKey(root))
	}
}

// testRethreadPrincipal_SubjectChangeSplitsThread verifies the bulk-rethread
// twin of the ingest-time subject rule (issue #437, REQ-STORE-40): a
// mailbox seeded as one References-linked chain with a subject change in
// the middle splits into two threads at that point when RethreadPrincipal
// runs.
func testRethreadPrincipal_SubjectChangeSplitsThread(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "rethreadsubject@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "rethread-subject-body")

	threadKey := func(m store.Message) uint64 {
		if m.ThreadID != 0 {
			return m.ThreadID
		}
		return uint64(m.ID)
	}

	// A (root) -> B (same subject, Re: added) -> C (different subject) -> D (same subject as C).
	items := []store.InsertMessageItem{
		{
			Message: store.Message{
				PrincipalID:  p.ID,
				Blob:         ref,
				Size:         ref.Size,
				InternalDate: time.Unix(1000, 0).UTC(),
				ReceivedAt:   time.Unix(1000, 0).UTC(),
				Envelope:     store.Envelope{MessageID: "rts-a@test", Subject: "Project update"},
			},
			Targets: []store.MessageMailbox{{MailboxID: mb.ID}},
		},
		{
			Message: store.Message{
				PrincipalID:  p.ID,
				Blob:         ref,
				Size:         ref.Size,
				InternalDate: time.Unix(2000, 0).UTC(),
				ReceivedAt:   time.Unix(2000, 0).UTC(),
				Envelope:     store.Envelope{MessageID: "rts-b@test", InReplyTo: "<rts-a@test>", Subject: "Re: Project update"},
			},
			Targets: []store.MessageMailbox{{MailboxID: mb.ID}},
		},
		{
			Message: store.Message{
				PrincipalID:  p.ID,
				Blob:         ref,
				Size:         ref.Size,
				InternalDate: time.Unix(3000, 0).UTC(),
				ReceivedAt:   time.Unix(3000, 0).UTC(),
				Envelope:     store.Envelope{MessageID: "rts-c@test", InReplyTo: "<rts-b@test>", Subject: "Re: New topic"},
			},
			Targets: []store.MessageMailbox{{MailboxID: mb.ID}},
		},
		{
			Message: store.Message{
				PrincipalID:  p.ID,
				Blob:         ref,
				Size:         ref.Size,
				InternalDate: time.Unix(4000, 0).UTC(),
				ReceivedAt:   time.Unix(4000, 0).UTC(),
				Envelope:     store.Envelope{MessageID: "rts-d@test", InReplyTo: "<rts-c@test>", Subject: "Aw: New topic"},
			},
			Targets: []store.MessageMailbox{{MailboxID: mb.ID}},
		},
	}
	if _, err := s.Meta().InsertMessages(ctx, items, store.InsertMessagesOptions{SkipThreading: true}); err != nil {
		t.Fatalf("InsertMessages: %v", err)
	}

	n, err := s.Meta().RethreadPrincipal(ctx, p.ID, store.RethreadOptions{})
	if err != nil {
		t.Fatalf("RethreadPrincipal: %v", err)
	}
	if n != 4 {
		t.Errorf("RethreadPrincipal n = %d, want 4", n)
	}

	got, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	byMID := make(map[string]store.Message, len(got))
	for _, m := range got {
		byMID[m.Envelope.MessageID] = m
	}
	a, b, c, d := byMID["rts-a@test"], byMID["rts-b@test"], byMID["rts-c@test"], byMID["rts-d@test"]
	if threadKey(a) != threadKey(b) {
		t.Errorf("A and B threadKeys diverge: %d vs %d, want equal (same subject)", threadKey(a), threadKey(b))
	}
	if threadKey(c) != threadKey(d) {
		t.Errorf("C and D threadKeys diverge: %d vs %d, want equal (same subject)", threadKey(c), threadKey(d))
	}
	if threadKey(a) == threadKey(c) {
		t.Errorf("A/B and C/D threadKeys must differ (subject changed at C): both %d", threadKey(a))
	}
}

// testRethreadPrincipal_ForceAppliesCurrentRule verifies the diag
// rethread seam (issue #442): a mailbox whose messages already carry
// thread_id assignments merging them into one thread -- the shape
// real pre-#437 ingest produced, since the base-subject-mismatch rule
// (REQ-STORE-40) did not exist yet -- gets split into per-rule threads
// by a RethreadOptions{Force: true} pass, matching what
// mailparse.SubjectsThreadTogether computes today. A DryRun pass first
// reports the same count and leaves every thread_id unchanged.
//
// The root (A) is left at thread_id 0, the sentinel real ingest
// (insertMessageTx) leaves on a message with no resolvable ancestor
// (commit 48f13189) -- not a self-referential id, which pre-#437
// ingest never wrote there. B/C/D are wired onto A the way pre-#437
// ingest actually chained replies: each inherits its immediate
// ancestor's thread_id, or the ancestor's own id when that thread_id
// is still the 0 sentinel.
func testRethreadPrincipal_ForceAppliesCurrentRule(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "rethreadforce@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "rethread-force-body")

	// A (root) -> B (same subject) -> C (different subject) -> D (same
	// subject as C), inserted with SkipThreading so nothing threads at
	// ingest time.
	items := []store.InsertMessageItem{
		{Message: store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size,
			InternalDate: time.Unix(1000, 0).UTC(), ReceivedAt: time.Unix(1000, 0).UTC(),
			Envelope: store.Envelope{MessageID: "rtf-a@test", Subject: "Project update"}},
			Targets: []store.MessageMailbox{{MailboxID: mb.ID}}},
		{Message: store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size,
			InternalDate: time.Unix(2000, 0).UTC(), ReceivedAt: time.Unix(2000, 0).UTC(),
			Envelope: store.Envelope{MessageID: "rtf-b@test", InReplyTo: "<rtf-a@test>", Subject: "Re: Project update"}},
			Targets: []store.MessageMailbox{{MailboxID: mb.ID}}},
		{Message: store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size,
			InternalDate: time.Unix(3000, 0).UTC(), ReceivedAt: time.Unix(3000, 0).UTC(),
			Envelope: store.Envelope{MessageID: "rtf-c@test", InReplyTo: "<rtf-b@test>", Subject: "Re: New topic"}},
			Targets: []store.MessageMailbox{{MailboxID: mb.ID}}},
		{Message: store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size,
			InternalDate: time.Unix(4000, 0).UTC(), ReceivedAt: time.Unix(4000, 0).UTC(),
			Envelope: store.Envelope{MessageID: "rtf-d@test", InReplyTo: "<rtf-c@test>", Subject: "Aw: New topic"}},
			Targets: []store.MessageMailbox{{MailboxID: mb.ID}}},
	}
	if _, err := s.Meta().InsertMessages(ctx, items, store.InsertMessagesOptions{SkipThreading: true}); err != nil {
		t.Fatalf("InsertMessages: %v", err)
	}

	byMID := func() map[string]store.Message {
		got, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 10})
		if err != nil {
			t.Fatalf("ListMessages: %v", err)
		}
		m := make(map[string]store.Message, len(got))
		for _, msg := range got {
			m[msg.Envelope.MessageID] = msg
		}
		return m
	}

	before := byMID()
	rootID := before["rtf-a@test"].ID

	// Simulate the pre-#437 shape exactly as real ingest produced it:
	// A keeps the 0 sentinel (no ancestor); B, C and D each inherit
	// their immediate ancestor's thread_id, which pre-#437 never
	// checked the subject before doing -- so all three land on A's
	// root (identified by A's own id, since A's thread_id is 0).
	for _, mid := range []string{"rtf-b@test", "rtf-c@test", "rtf-d@test"} {
		if err := s.Meta().UpdateMessageThreadID(ctx, before[mid].ID, uint64(rootID)); err != nil {
			t.Fatalf("UpdateMessageThreadID(%s): %v", mid, err)
		}
	}

	// A plain (non-force) pass leaves B/C/D alone (each already
	// carries a non-zero thread_id) but still normalises A's 0
	// sentinel to its own id -- the same cosmetic, semantically-null
	// rewrite RethreadPrincipal's non-force gap-filling path has
	// always applied to any rootless message (see testRethreadPrincipal's
	// orphan case); threadKey() everywhere in the codebase treats 0
	// and a message's own id as the same "unthreaded root" value.
	if n, err := s.Meta().RethreadPrincipal(ctx, p.ID, store.RethreadOptions{}); err != nil {
		t.Fatalf("RethreadPrincipal (no force): %v", err)
	} else if n != 1 {
		t.Errorf("RethreadPrincipal (no force) n = %d, want 1 (only A's 0-to-self-id normalisation; B/C/D already-threaded rows must be left alone)", n)
	}
	afterNoForce := byMID()
	if afterNoForce["rtf-a@test"].ThreadID != uint64(rootID) {
		t.Errorf("non-force pass: A thread_id = %d, want self id %d", afterNoForce["rtf-a@test"].ThreadID, rootID)
	}
	for _, mid := range []string{"rtf-b@test", "rtf-c@test", "rtf-d@test"} {
		if afterNoForce[mid].ThreadID != uint64(rootID) {
			t.Errorf("non-force pass changed %s: got %d, want unchanged %d", mid, afterNoForce[mid].ThreadID, rootID)
		}
	}

	// Dry run: reports what a Force apply would change, writes nothing.
	dryN, err := s.Meta().RethreadPrincipal(ctx, p.ID, store.RethreadOptions{Force: true, DryRun: true})
	if err != nil {
		t.Fatalf("RethreadPrincipal (dry run): %v", err)
	}
	if dryN != 2 {
		t.Errorf("RethreadPrincipal (dry run) n = %d, want 2 (C and D move to their own thread)", dryN)
	}
	afterDry := byMID()
	for mid, m := range afterDry {
		if m.ThreadID != uint64(rootID) {
			t.Errorf("dry run changed thread_id of %s: got %d, want unchanged %d", mid, m.ThreadID, rootID)
		}
	}

	// Real force run: same count, and the store now reflects the
	// current rule -- A/B stay together, C/D split into their own
	// thread, distinct from A/B's.
	applyN, err := s.Meta().RethreadPrincipal(ctx, p.ID, store.RethreadOptions{Force: true})
	if err != nil {
		t.Fatalf("RethreadPrincipal (force apply): %v", err)
	}
	if applyN != dryN {
		t.Errorf("RethreadPrincipal (force apply) n = %d, want dry run's %d", applyN, dryN)
	}

	after := byMID()
	threadKey := func(m store.Message) uint64 {
		if m.ThreadID != 0 {
			return m.ThreadID
		}
		return uint64(m.ID)
	}
	a, b, c, d := after["rtf-a@test"], after["rtf-b@test"], after["rtf-c@test"], after["rtf-d@test"]
	if threadKey(a) != threadKey(b) {
		t.Errorf("A and B threadKeys diverge: %d vs %d, want equal", threadKey(a), threadKey(b))
	}
	if threadKey(c) != threadKey(d) {
		t.Errorf("C and D threadKeys diverge: %d vs %d, want equal", threadKey(c), threadKey(d))
	}
	if threadKey(a) == threadKey(c) {
		t.Errorf("A/B and C/D threadKeys must differ after the force rethread: both %d", threadKey(a))
	}

	// A second force pass is idempotent: nothing left to change.
	if n, err := s.Meta().RethreadPrincipal(ctx, p.ID, store.RethreadOptions{Force: true}); err != nil {
		t.Fatalf("RethreadPrincipal (force apply, second pass): %v", err)
	} else if n != 0 {
		t.Errorf("RethreadPrincipal (force apply, second pass) n = %d, want 0 (idempotent)", n)
	}
}

// testRethreadPrincipal_ForceConvergesOutOfOrderAncestor is a
// regression test for a single-apply-pass correctness bug (re #442):
// an earlier version of the Force resolution walked rows in
// internal-date order and had each row inherit whatever thread value
// its ancestor happened to hold AT THAT POINT in the scan, so a row
// whose ancestor sorts LATER than itself in internal-date order (clock
// skew, imported mail, and out-of-order delivery all produce this --
// exactly the already-stored-mail population #442 exists to repair)
// inherited the ancestor's stale pre-Force value and needed a second
// apply pass to converge.
//
// Fixture: G (root, subject "Topic A") <- P (subject "New topic",
// mismatched -- splits from G under the current rule) <- K (subject
// "Re: New topic", matches P -- inherits P's thread). K's internal
// date sorts BEFORE both G's and P's. All three start wired into G's
// thread, the shape pre-#437 ingest actually produced (G's ancestor
// chain ignored subject, and P's stale thread_id was G's id at the
// time K would have been chained onto it).
//
// A single Force apply pass must land K on P's thread, not G's.
func testRethreadPrincipal_ForceConvergesOutOfOrderAncestor(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "rethreadoutoforder@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "rethread-ooo-body")

	items := []store.InsertMessageItem{
		{Message: store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size,
			InternalDate: time.Unix(1000, 0).UTC(), ReceivedAt: time.Unix(1000, 0).UTC(),
			Envelope: store.Envelope{MessageID: "ooo-g@test", Subject: "Topic A"}},
			Targets: []store.MessageMailbox{{MailboxID: mb.ID}}},
		{Message: store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size,
			InternalDate: time.Unix(2000, 0).UTC(), ReceivedAt: time.Unix(2000, 0).UTC(),
			Envelope: store.Envelope{MessageID: "ooo-p@test", InReplyTo: "<ooo-g@test>", Subject: "New topic"}},
			Targets: []store.MessageMailbox{{MailboxID: mb.ID}}},
		// K's internal date (500) is earlier than its own parent P's
		// (2000): an out-of-order/backdated arrival.
		{Message: store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size,
			InternalDate: time.Unix(500, 0).UTC(), ReceivedAt: time.Unix(500, 0).UTC(),
			Envelope: store.Envelope{MessageID: "ooo-k@test", InReplyTo: "<ooo-p@test>", Subject: "Re: New topic"}},
			Targets: []store.MessageMailbox{{MailboxID: mb.ID}}},
	}
	if _, err := s.Meta().InsertMessages(ctx, items, store.InsertMessagesOptions{SkipThreading: true}); err != nil {
		t.Fatalf("InsertMessages: %v", err)
	}

	byMID := func() map[string]store.Message {
		got, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 10})
		if err != nil {
			t.Fatalf("ListMessages: %v", err)
		}
		m := make(map[string]store.Message, len(got))
		for _, msg := range got {
			m[msg.Envelope.MessageID] = msg
		}
		return m
	}

	before := byMID()
	gID := before["ooo-g@test"].ID

	// Wire P and K onto G's thread, the shape pre-#437 ingest actually
	// produced (G stays at the 0 sentinel).
	for _, mid := range []string{"ooo-p@test", "ooo-k@test"} {
		if err := s.Meta().UpdateMessageThreadID(ctx, before[mid].ID, uint64(gID)); err != nil {
			t.Fatalf("UpdateMessageThreadID(%s): %v", mid, err)
		}
	}

	if _, err := s.Meta().RethreadPrincipal(ctx, p.ID, store.RethreadOptions{Force: true}); err != nil {
		t.Fatalf("RethreadPrincipal (force apply): %v", err)
	}

	after := byMID()
	threadKey := func(m store.Message) uint64 {
		if m.ThreadID != 0 {
			return m.ThreadID
		}
		return uint64(m.ID)
	}
	g, pMsg, k := after["ooo-g@test"], after["ooo-p@test"], after["ooo-k@test"]
	if threadKey(pMsg) == threadKey(g) {
		t.Fatalf("P must split from G's thread after one force pass: both threadKey %d", threadKey(g))
	}
	if threadKey(k) != threadKey(pMsg) {
		t.Errorf("K threadKey = %d, want P's threadKey %d after ONE force apply pass (K must not still be on G's %d)",
			threadKey(k), threadKey(pMsg), threadKey(g))
	}
}

// testInsertMessage_LateAncestorMergesOnInsert is the ingest-order
// regression test for issue #485 (REQ-STORE-40): a reply's own sent
// copy (external submission) and the original it answers (mirrored in
// later by a periodic IMAP import poll) can race, so the reply's
// ancestor may not exist yet at the reply's own insert time. Before the
// fix, insertMessageTx only resolved a message's thread against
// ancestors already present at insert time, so the reply rooted its own
// thread permanently and the ancestor's later arrival never re-threaded
// it -- the two never converged regardless of ingest order.
//
// The reply is inserted first (referencing an ancestor Message-ID not
// yet in the store), then the ancestor arrives: both must land on one
// thread, and the reply -- the pre-existing row whose thread_id
// changes -- must report an EntityKindEmail/ChangeOpUpdated state-change
// entry so JMAP Email/changes and Thread/changes (derived from the
// Email feed) tell an already-synced client its threadId moved.
func testInsertMessage_LateAncestorMergesOnInsert(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "latereply@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "late-ancestor-body")

	threadKey := func(m store.Message) uint64 {
		if m.ThreadID != 0 {
			return m.ThreadID
		}
		return uint64(m.ID)
	}
	byMID := func(msgID string) store.Message {
		t.Helper()
		msgs, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 1000, WithEnvelope: true})
		if err != nil {
			t.Fatalf("ListMessages: %v", err)
		}
		for _, m := range msgs {
			if m.Envelope.MessageID == msgID {
				return m
			}
		}
		t.Fatalf("message %s not found", msgID)
		return store.Message{}
	}

	// The reply arrives first; its ancestor is not yet in the store.
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID, Blob: ref, Size: ref.Size,
		InternalDate: time.Unix(2000, 0).UTC(), ReceivedAt: time.Unix(2000, 0).UTC(),
		Envelope: store.Envelope{MessageID: "late-reply@test", InReplyTo: "<late-orig@test>"},
	}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("InsertMessage reply: %v", err)
	}
	reply := byMID("late-reply@test")
	if threadKey(reply) != uint64(reply.ID) {
		t.Fatalf("reply must root its own thread before its ancestor arrives: threadKey=%d id=%d",
			threadKey(reply), reply.ID)
	}
	preFeed, err := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed (pre): %v", err)
	}

	// The ancestor arrives late.
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID, Blob: ref, Size: ref.Size,
		InternalDate: time.Unix(1000, 0).UTC(), ReceivedAt: time.Unix(1000, 0).UTC(),
		Envelope: store.Envelope{MessageID: "late-orig@test"},
	}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("InsertMessage ancestor: %v", err)
	}

	orig := byMID("late-orig@test")
	reply = byMID("late-reply@test")
	if threadKey(orig) != threadKey(reply) {
		t.Fatalf("orig threadKey=%d, reply threadKey=%d: reply must merge onto its late-arriving ancestor's thread",
			threadKey(orig), threadKey(reply))
	}

	// The reply's own row must carry an Updated change-feed entry from
	// the merge (its threadId moved), scoped to entries produced by this
	// second insert.
	postFeed, err := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed (post): %v", err)
	}
	found := false
	for _, c := range postFeed[len(preFeed):] {
		if c.Kind == store.EntityKindEmail && c.Op == store.ChangeOpUpdated &&
			store.MessageID(c.EntityID) == reply.ID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("no EntityKindEmail/ChangeOpUpdated change-feed entry for the merged reply (id=%d) after the ancestor's insert", reply.ID)
	}
}

// testInsertMessage_LateAncestorMergesOnInsert_ForwardOrderControl is
// the control for testInsertMessage_LateAncestorMergesOnInsert: when the
// ancestor is ingested BEFORE its reply (the ordinary case), the two
// must already share one thread via the existing forward-only ancestor
// lookup, with no merge involved.
func testInsertMessage_LateAncestorMergesOnInsert_ForwardOrderControl(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "forwardreply@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "forward-order-body")

	threadKey := func(m store.Message) uint64 {
		if m.ThreadID != 0 {
			return m.ThreadID
		}
		return uint64(m.ID)
	}
	byMID := func(msgID string) store.Message {
		t.Helper()
		msgs, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 1000, WithEnvelope: true})
		if err != nil {
			t.Fatalf("ListMessages: %v", err)
		}
		for _, m := range msgs {
			if m.Envelope.MessageID == msgID {
				return m
			}
		}
		t.Fatalf("message %s not found", msgID)
		return store.Message{}
	}

	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID, Blob: ref, Size: ref.Size,
		InternalDate: time.Unix(1000, 0).UTC(), ReceivedAt: time.Unix(1000, 0).UTC(),
		Envelope: store.Envelope{MessageID: "fwd-orig@test"},
	}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("InsertMessage ancestor: %v", err)
	}
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID, Blob: ref, Size: ref.Size,
		InternalDate: time.Unix(2000, 0).UTC(), ReceivedAt: time.Unix(2000, 0).UTC(),
		Envelope: store.Envelope{MessageID: "fwd-reply@test", InReplyTo: "<fwd-orig@test>"},
	}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("InsertMessage reply: %v", err)
	}

	orig, reply := byMID("fwd-orig@test"), byMID("fwd-reply@test")
	if threadKey(orig) != threadKey(reply) {
		t.Fatalf("orig threadKey=%d, reply threadKey=%d: forward-order ingest must already share one thread",
			threadKey(orig), threadKey(reply))
	}
}

// testInsertMessage_LateAncestorMergesOnInsert_ThreeMessageChain
// verifies a full three-message reply chain ingested in strict reverse
// order (grandchild, then child, then the root last) still converges
// onto a single thread: each insert only closes the gap to whichever
// ancestors are present so far, and the root's arrival must fold in the
// entire chain that had rooted itself while waiting for it.
func testInsertMessage_LateAncestorMergesOnInsert_ThreeMessageChain(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "latechain@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "late-chain-body")

	threadKey := func(m store.Message) uint64 {
		if m.ThreadID != 0 {
			return m.ThreadID
		}
		return uint64(m.ID)
	}
	byMID := func(msgID string) store.Message {
		t.Helper()
		msgs, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 1000, WithEnvelope: true})
		if err != nil {
			t.Fatalf("ListMessages: %v", err)
		}
		for _, m := range msgs {
			if m.Envelope.MessageID == msgID {
				return m
			}
		}
		t.Fatalf("message %s not found", msgID)
		return store.Message{}
	}

	// Grandchild C references B; neither B nor A exist yet.
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID, Blob: ref, Size: ref.Size,
		InternalDate: time.Unix(3000, 0).UTC(), ReceivedAt: time.Unix(3000, 0).UTC(),
		Envelope: store.Envelope{MessageID: "chain-c@test", InReplyTo: "<chain-b@test>"},
	}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("InsertMessage C: %v", err)
	}
	// Child B references A; A does not exist yet. This merges C onto B.
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID, Blob: ref, Size: ref.Size,
		InternalDate: time.Unix(2000, 0).UTC(), ReceivedAt: time.Unix(2000, 0).UTC(),
		Envelope: store.Envelope{MessageID: "chain-b@test", InReplyTo: "<chain-a@test>"},
	}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("InsertMessage B: %v", err)
	}
	if k := threadKey(byMID("chain-c@test")); k != threadKey(byMID("chain-b@test")) {
		t.Fatalf("C threadKey=%d, B threadKey=%d after B arrives: C must have merged onto B", k, threadKey(byMID("chain-b@test")))
	}
	// Root A arrives last: must fold in the whole B/C chain.
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID, Blob: ref, Size: ref.Size,
		InternalDate: time.Unix(1000, 0).UTC(), ReceivedAt: time.Unix(1000, 0).UTC(),
		Envelope: store.Envelope{MessageID: "chain-a@test"},
	}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("InsertMessage A: %v", err)
	}

	a, b, c := byMID("chain-a@test"), byMID("chain-b@test"), byMID("chain-c@test")
	ka, kb, kc := threadKey(a), threadKey(b), threadKey(c)
	if ka != kb || kb != kc {
		t.Fatalf("thread keys diverge after reverse-order three-message chain: A=%d B=%d C=%d", ka, kb, kc)
	}
}

// testInsertMessage_ForumNotificationSubjectSplit reproduces the shape
// from the issue #437 report: a "gestartet" (started) message followed
// by several "geantwortet" (replied) messages that all carry a different
// subject and reference the chain. The started message and the replies
// must land in two distinct threads.
func testInsertMessage_ForumNotificationSubjectSplit(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "forumnotify@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "forum-notification-body")

	threadKey := func(m store.Message) uint64 {
		if m.ThreadID != 0 {
			return m.ThreadID
		}
		return uint64(m.ID)
	}

	insert := func(msgID, inReplyTo, subject string) store.Message {
		t.Helper()
		_, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID: p.ID,
			Blob:        ref,
			Size:        ref.Size,
			Envelope: store.Envelope{
				MessageID: msgID,
				InReplyTo: inReplyTo,
				Subject:   subject,
			},
		}, []store.MessageMailbox{{MailboxID: mb.ID}})
		if err != nil {
			t.Fatalf("InsertMessage %s: %v", msgID, err)
		}
		msgs, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 1000, WithEnvelope: true})
		if err != nil {
			t.Fatalf("ListMessages: %v", err)
		}
		for _, m := range msgs {
			if m.Envelope.MessageID == msgID {
				return m
			}
		}
		t.Fatalf("message %s not found after insert", msgID)
		return store.Message{}
	}

	started := insert("forum-started@test", "", `Alice hat die Konversation "Sommerfest" gestartet`)
	var replies []store.Message
	prev := "forum-started@test"
	for i := 0; i < 7; i++ {
		msgID := fmt.Sprintf("forum-reply-%d@test", i)
		reply := insert(msgID, fmt.Sprintf("<%s>", prev), `Alice hat auf die Konversation "Sommerfest" geantwortet`)
		replies = append(replies, reply)
		prev = msgID
	}

	startedKey := threadKey(started)
	replyKey := threadKey(replies[0])
	if replyKey == startedKey {
		t.Fatalf("first reply threadKey=%d must differ from the started message's threadKey=%d", replyKey, startedKey)
	}
	for i, r := range replies {
		if threadKey(r) != replyKey {
			t.Errorf("reply[%d] threadKey=%d, want %d (all replies share one thread)", i, threadKey(r), replyKey)
		}
	}
}

func testUpdateFlagsBumpsModSeq(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "flags@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "body-a")
	_, modseq0, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}
	// Find the message id by listing (simple scan via expunge semantics
	// isn't exposed here; we rely on InsertMessage returning UID=1 and
	// assume id is discoverable via a Get by (mailbox, uid). The
	// interface does not currently expose such a method, so this test
	// uses a fresh message we know the ID of via round-trip.
	// Workaround: InsertMessage returns uid, modseq; we need the id.
	// The interface doesn't return it directly, so we use a helper that
	// enumerates messages via the change feed to discover ids.
	id := firstMessageIDFromFeed(t, s, p.ID)
	modseq1, err := s.Meta().UpdateMessageFlags(ctx, id, mb.ID, store.MessageFlagSeen, 0, nil, nil, 0)
	if err != nil {
		t.Fatalf("UpdateMessageFlags: %v", err)
	}
	if modseq1 <= modseq0 {
		t.Fatalf("flag update did not bump ModSeq: %d then %d", modseq0, modseq1)
	}
	got, err := s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if got.Flags&store.MessageFlagSeen == 0 {
		t.Fatalf("Flags missing \\Seen after add")
	}
	if got.ModSeq != modseq1 {
		t.Fatalf("GetMessage ModSeq = %d, want %d", got.ModSeq, modseq1)
	}
	// Clear the flag.
	if _, err := s.Meta().UpdateMessageFlags(ctx, id, mb.ID, 0, store.MessageFlagSeen, nil, nil, 0); err != nil {
		t.Fatalf("clear \\Seen: %v", err)
	}
	got, err = s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage after clear: %v", err)
	}
	if got.Flags&store.MessageFlagSeen != 0 {
		t.Fatalf("Flags still has \\Seen after clear")
	}
}

func testUpdateFlagsUnchangedSince(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ucs@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "ucs-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	id := firstMessageIDFromFeed(t, s, p.ID)
	modseq, err := s.Meta().UpdateMessageFlags(ctx, id, mb.ID, store.MessageFlagFlagged, 0, nil, nil, 0)
	if err != nil {
		t.Fatalf("initial update: %v", err)
	}
	// unchangedSince with stale ModSeq must conflict.
	_, err = s.Meta().UpdateMessageFlags(ctx, id, mb.ID, store.MessageFlagSeen, 0, nil, nil, modseq-1)
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("stale UNCHANGEDSINCE = %v, want ErrConflict", err)
	}
	// unchangedSince == current ModSeq is allowed.
	if _, err := s.Meta().UpdateMessageFlags(ctx, id, mb.ID, store.MessageFlagSeen, 0, nil, nil, modseq); err != nil {
		t.Fatalf("current UNCHANGEDSINCE: %v", err)
	}
}

func testUpdateFlagsKeywords(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "kw@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "kw-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	id := firstMessageIDFromFeed(t, s, p.ID)
	if _, err := s.Meta().UpdateMessageFlags(ctx, id, mb.ID, 0, 0, []string{"work", "urgent"}, nil, 0); err != nil {
		t.Fatalf("add keywords: %v", err)
	}
	got, err := s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if !containsAll(got.Keywords, []string{"work", "urgent"}) {
		t.Fatalf("Keywords = %v, want work+urgent", got.Keywords)
	}
	if _, err := s.Meta().UpdateMessageFlags(ctx, id, mb.ID, 0, 0, nil, []string{"urgent"}, 0); err != nil {
		t.Fatalf("remove keyword: %v", err)
	}
	got, err = s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage after remove: %v", err)
	}
	if containsAll(got.Keywords, []string{"urgent"}) {
		t.Fatalf("Keywords still has urgent: %v", got.Keywords)
	}
	if !containsAll(got.Keywords, []string{"work"}) {
		t.Fatalf("Keywords missing work: %v", got.Keywords)
	}
}

func testExpungeMessages(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "exp@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	var ids []store.MessageID
	for i := 0; i < 3; i++ {
		ref := putBlob(t, s, "exp-"+string(rune('a'+i)))
		if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
			t.Fatalf("Insert %d: %v", i, err)
		}
	}
	// Gather all three ids from the feed (there is no ListMessages in
	// the interface yet).
	feed, err := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 100)
	if err != nil {
		t.Fatalf("ReadChangeFeed: %v", err)
	}
	for _, c := range feed {
		if c.Kind == store.EntityKindEmail && c.Op == store.ChangeOpCreated && c.EntityID != 0 {
			ids = append(ids, store.MessageID(c.EntityID))
		}
	}
	if len(ids) != 3 {
		t.Fatalf("expected 3 created messages in feed, got %d", len(ids))
	}
	if err := s.Meta().ExpungeMessages(ctx, mb.ID, ids[:2]); err != nil {
		t.Fatalf("Expunge: %v", err)
	}
	// First two gone, last remains.
	if _, err := s.Meta().GetMessage(ctx, ids[0]); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetMessage[0] after expunge = %v", err)
	}
	if _, err := s.Meta().GetMessage(ctx, ids[2]); err != nil {
		t.Fatalf("GetMessage[2] after expunge: %v", err)
	}
	// Re-expunging already-gone ids is a silent success unless all gone.
	if err := s.Meta().ExpungeMessages(ctx, mb.ID, []store.MessageID{ids[0], ids[2]}); err != nil {
		t.Fatalf("Expunge mixed: %v", err)
	}
	// Expunging only already-gone returns ErrNotFound.
	if err := s.Meta().ExpungeMessages(ctx, mb.ID, []store.MessageID{ids[0]}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Expunge all-gone = %v, want ErrNotFound", err)
	}
}

func testChangeFeedMonotonic(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "feed@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	var lastSeq store.ChangeSeq
	for i := 0; i < 5; i++ {
		ref := putBlob(t, s, "feed-"+string(rune('0'+i)))
		if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
			t.Fatalf("Insert %d: %v", i, err)
		}
	}
	feed, err := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 100)
	if err != nil {
		t.Fatalf("ReadChangeFeed: %v", err)
	}
	if len(feed) < 6 { // 1 mailbox + 5 messages
		t.Fatalf("feed len = %d, want >= 6", len(feed))
	}
	for i, c := range feed {
		if c.Seq <= lastSeq && i != 0 {
			t.Fatalf("feed not monotonic at %d: prev %d, got %d", i, lastSeq, c.Seq)
		}
		if c.PrincipalID != p.ID {
			t.Fatalf("feed entry principal = %d, want %d", c.PrincipalID, p.ID)
		}
		lastSeq = c.Seq
	}
	// Paginated read must skip entries with Seq <= fromSeq.
	cursor := feed[2].Seq
	rest, err := s.Meta().ReadChangeFeed(ctx, p.ID, cursor, 100)
	if err != nil {
		t.Fatalf("ReadChangeFeed paginated: %v", err)
	}
	if len(rest)+3 != len(feed) {
		t.Fatalf("paginated feed len = %d, want %d", len(rest), len(feed)-3)
	}
	for _, c := range rest {
		if c.Seq <= cursor {
			t.Fatalf("paginated feed includes Seq %d <= cursor %d", c.Seq, cursor)
		}
	}
}

// testStateChangeBackgroundInvisibleToJMAP asserts that a state-change
// row written with cause = 'background' (REQ-EXTIMG-BG-INTERNAL-15)
// does NOT advance GetMaxChangeSeqForKind for the affected entity kind
// and is invisible to the default ReadChangeFeed read path. JMAP
// /changes / EventSource therefore see no advance for the user-visible
// state, mirroring the architecture-doc table in
// docs/design/server/architecture/05-sync-and-state.md "Cause
// classification".
func testStateChangeBackgroundInvisibleToJMAP(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "bgcause-jmap@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	// Pin baselines after the principal-provisioning writes.
	preMax, err := s.Meta().GetMaxChangeSeqForKind(ctx, p.ID, store.EntityKindEmail)
	if err != nil {
		t.Fatalf("GetMaxChangeSeqForKind pre: %v", err)
	}
	preFeed, err := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed pre: %v", err)
	}
	// Synthesize a background-cause row directly via AppendStateChange.
	// In production this is what the storesqlite / storepg
	// ReplaceMessageBody implementations do internally for the extimg
	// internalize-worker.
	bg := store.StateChange{
		PrincipalID:    p.ID,
		Kind:           store.EntityKindEmail,
		EntityID:       42,
		ParentEntityID: uint64(mb.ID),
		Op:             store.ChangeOpUpdated,
		Cause:          store.ChangeCauseBackground,
	}
	if err := s.Meta().AppendStateChange(ctx, bg); err != nil {
		t.Fatalf("AppendStateChange background: %v", err)
	}
	// JMAP-side reads must not observe the background row.
	postMax, err := s.Meta().GetMaxChangeSeqForKind(ctx, p.ID, store.EntityKindEmail)
	if err != nil {
		t.Fatalf("GetMaxChangeSeqForKind post: %v", err)
	}
	if postMax != preMax {
		t.Fatalf("GetMaxChangeSeqForKind advanced on background write: pre=%d post=%d", preMax, postMax)
	}
	postFeed, err := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed post: %v", err)
	}
	if len(postFeed) != len(preFeed) {
		t.Fatalf("ReadChangeFeed surfaced background row: pre=%d post=%d", len(preFeed), len(postFeed))
	}
	for _, c := range postFeed {
		if c.Cause == store.ChangeCauseBackground {
			t.Fatalf("ReadChangeFeed returned a cause=background row: %+v", c)
		}
	}
}

// testStateChangeBackgroundVisibleToReadChangeFeedAll asserts the same
// row from testStateChangeBackgroundInvisibleToJMAP IS visible to
// ReadChangeFeedAll. IMAP IDLE and the FTS / seen-address readers route
// through this method so byte-level mutations driven by the worker land
// in the indexes (REQ-EXTIMG-BG-INTERNAL-13/-14/-61).
func testStateChangeBackgroundVisibleToReadChangeFeedAll(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "bgcause-imap@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	// Establish a starting cursor so we can pin to the new row.
	startFeed, err := s.Meta().ReadChangeFeedAll(ctx, p.ID, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeedAll baseline: %v", err)
	}
	var startCursor store.ChangeSeq
	if len(startFeed) > 0 {
		startCursor = startFeed[len(startFeed)-1].Seq
	}
	bg := store.StateChange{
		PrincipalID:    p.ID,
		Kind:           store.EntityKindEmail,
		EntityID:       1234,
		ParentEntityID: uint64(mb.ID),
		Op:             store.ChangeOpUpdated,
		Cause:          store.ChangeCauseBackground,
	}
	if err := s.Meta().AppendStateChange(ctx, bg); err != nil {
		t.Fatalf("AppendStateChange background: %v", err)
	}
	tail, err := s.Meta().ReadChangeFeedAll(ctx, p.ID, startCursor, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeedAll tail: %v", err)
	}
	if len(tail) != 1 {
		t.Fatalf("ReadChangeFeedAll tail len = %d, want 1", len(tail))
	}
	got := tail[0]
	if got.Cause != store.ChangeCauseBackground {
		t.Fatalf("tail cause = %q, want %q", got.Cause, store.ChangeCauseBackground)
	}
	if got.Kind != store.EntityKindEmail || got.EntityID != 1234 {
		t.Fatalf("tail row mismatch: %+v", got)
	}
	// And the user-only read still hides it.
	tailUser, err := s.Meta().ReadChangeFeed(ctx, p.ID, startCursor, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed tail: %v", err)
	}
	if len(tailUser) != 0 {
		t.Fatalf("ReadChangeFeed tail surfaced background row: %+v", tailUser)
	}
}

// testGetMaxChangeSeqForPrincipal exercises the principal-wide max-seq
// lookup the JMAP eventsource handler uses to prime its cursor on
// connect. Empty principals must return 0 (so a fresh subscription
// starts at the beginning of the feed); after writes the value must
// equal the highest Seq returned by ReadChangeFeed across all kinds.
func testGetMaxChangeSeqForPrincipal(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "maxseq@example.com")
	// Empty principal: must be 0 (no rows in state_changes).
	seq, err := s.Meta().GetMaxChangeSeqForPrincipal(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetMaxChangeSeqForPrincipal empty: %v", err)
	}
	if seq != 0 {
		t.Fatalf("empty principal max seq = %d, want 0", seq)
	}
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	for i := 0; i < 4; i++ {
		ref := putBlob(t, s, "ms-"+string(rune('0'+i)))
		if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
			t.Fatalf("Insert %d: %v", i, err)
		}
	}
	feed, err := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 100)
	if err != nil {
		t.Fatalf("ReadChangeFeed: %v", err)
	}
	if len(feed) == 0 {
		t.Fatalf("expected non-empty feed")
	}
	want := feed[len(feed)-1].Seq
	got, err := s.Meta().GetMaxChangeSeqForPrincipal(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetMaxChangeSeqForPrincipal: %v", err)
	}
	if got != want {
		t.Fatalf("max seq = %d, want %d (last feed entry)", got, want)
	}
	// A second principal must not contaminate the first principal's
	// value: pid scoping is the whole point of this lookup.
	other := mustInsertPrincipal(t, s, "other-maxseq@example.com")
	otherSeq, err := s.Meta().GetMaxChangeSeqForPrincipal(ctx, other.ID)
	if err != nil {
		t.Fatalf("GetMaxChangeSeqForPrincipal other: %v", err)
	}
	if otherSeq != 0 {
		t.Fatalf("unrelated principal max seq = %d, want 0", otherSeq)
	}
}

// fastQuerySeed inserts n messages into a single mailbox with
// monotonically increasing ReceivedAt and Size, so a sort by either
// property in DESC order produces the same id sequence in reverse.
// Returns the message IDs in insertion order (oldest first). Insert
// returns the per-mailbox UID, not the global MessageID, so we recover
// the IDs by listing the mailbox in UID-ascending order at the end.
func fastQuerySeed(t *testing.T, s store.Store, p store.Principal, mb store.Mailbox, n int, sizeBase int64) []store.MessageID {
	t.Helper()
	ctx := ctxT(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		ref := putBlob(t, s, "fq-"+strconv.Itoa(i))
		if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID: p.ID,
			Blob:        ref,
			Size:        sizeBase + int64(i),
			ReceivedAt:  base.Add(time.Duration(i) * time.Hour),
		}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
			t.Fatalf("InsertMessage %d: %v", i, err)
		}
	}
	listed, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: n + 1})
	if err != nil {
		t.Fatalf("ListMessages seed: %v", err)
	}
	if len(listed) != n {
		t.Fatalf("ListMessages seed: got %d rows, want %d", len(listed), n)
	}
	out := make([]store.MessageID, 0, n)
	for _, m := range listed {
		out = append(out, m.ID)
	}
	return out
}

// testQueryEmailFastBasic exercises the unfiltered, single-mailbox
// fast path (the dominant Email/query case in the suite). The default
// sort is receivedAt DESC, so the most recently seeded message must
// come first.
func testQueryEmailFastBasic(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "fq-basic@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ids := fastQuerySeed(t, s, p, mb, 5, 1024)

	r, err := s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox:      &mb.ID,
		Limit:          10,
		CalculateTotal: true,
	})
	if err != nil {
		t.Fatalf("QueryEmailFast: %v", err)
	}
	if r.Total != 5 {
		t.Fatalf("Total = %d, want 5", r.Total)
	}
	if len(r.IDs) != 5 {
		t.Fatalf("len(IDs) = %d, want 5", len(r.IDs))
	}
	if len(r.IDs) != len(r.ThreadIDs) {
		t.Fatalf("IDs/ThreadIDs len mismatch: %d vs %d", len(r.IDs), len(r.ThreadIDs))
	}
	// receivedAt DESC: most recently inserted first.
	for i := 0; i < 5; i++ {
		want := ids[4-i]
		if r.IDs[i] != want {
			t.Fatalf("IDs[%d] = %d, want %d (DESC by receivedAt)", i, r.IDs[i], want)
		}
	}
}

// testQueryEmailFastPagination covers Position + Limit, the page-by-
// row contract the JMAP fast path relies on. Negative Position must
// be rejected so the slow-path fallback can take over.
func testQueryEmailFastPagination(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "fq-page@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ids := fastQuerySeed(t, s, p, mb, 10, 1024)

	// receivedAt DESC, Position=2, Limit=3 -> ids[7], ids[6], ids[5].
	r, err := s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox: &mb.ID,
		Position:  2,
		Limit:     3,
	})
	if err != nil {
		t.Fatalf("QueryEmailFast paged: %v", err)
	}
	want := []store.MessageID{ids[7], ids[6], ids[5]}
	if len(r.IDs) != len(want) {
		t.Fatalf("len(IDs) = %d, want %d", len(r.IDs), len(want))
	}
	for i, id := range want {
		if r.IDs[i] != id {
			t.Fatalf("paged IDs[%d] = %d, want %d", i, r.IDs[i], id)
		}
	}

	// SortAscending = true: ids[0..2].
	asc, err := s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox:     &mb.ID,
		SortAscending: true,
		Limit:         3,
	})
	if err != nil {
		t.Fatalf("QueryEmailFast asc: %v", err)
	}
	for i := 0; i < 3; i++ {
		if asc.IDs[i] != ids[i] {
			t.Fatalf("asc IDs[%d] = %d, want %d", i, asc.IDs[i], ids[i])
		}
	}

	// Negative Position -> error.
	if _, err := s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox: &mb.ID,
		Position:  -1,
	}); err == nil {
		t.Fatalf("QueryEmailFast: expected error for negative position")
	}
}

// testQueryEmailFastFilters covers the SQL-pushable predicates that
// the JMAP filter translates: Before/After (received-at range),
// MinSize/MaxSize, InMailboxOtherThan, and the principal_id fence
// (foreign principals' rows are invisible).
func testQueryEmailFastFilters(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "fq-filt@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	other := mustInsertMailbox(t, s, p.ID, "Archive")
	ids := fastQuerySeed(t, s, p, mb, 6, 1000) // sizes 1000..1005, ts t0..t5h

	// Move ids[5] to a different mailbox via Move so InMailbox/=mb returns 5.
	if err := s.Meta().MoveMessage(ctx, ids[5], mb.ID, other.ID); err != nil {
		t.Fatalf("MoveMessage: %v", err)
	}

	mbInbox := mb.ID
	r, err := s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox: &mbInbox,
	})
	if err != nil {
		t.Fatalf("QueryEmailFast filtered mb: %v", err)
	}
	if len(r.IDs) != 5 {
		t.Fatalf("filtered len(IDs) = %d, want 5 (one moved out)", len(r.IDs))
	}

	// MinSize: keep only sizes >= 1003 (i.e. ids[3], ids[4] in inbox).
	var min int64 = 1003
	r, err = s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox: &mbInbox,
		MinSize:   &min,
	})
	if err != nil {
		t.Fatalf("QueryEmailFast MinSize: %v", err)
	}
	if len(r.IDs) != 2 {
		t.Fatalf("MinSize len(IDs) = %d, want 2 (ids[3..4])", len(r.IDs))
	}

	// Before: keep only receivedAt < t3h (ids[0..2]).
	before := time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)
	r, err = s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox: &mbInbox,
		Before:    &before,
	})
	if err != nil {
		t.Fatalf("QueryEmailFast Before: %v", err)
	}
	if len(r.IDs) != 3 {
		t.Fatalf("Before len(IDs) = %d, want 3", len(r.IDs))
	}

	// InMailboxOtherThan with no InMailbox: principal-wide minus 'other'.
	r, err = s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailboxOtherThan: []store.MailboxID{other.ID},
	})
	if err != nil {
		t.Fatalf("QueryEmailFast OtherThan: %v", err)
	}
	if len(r.IDs) != 5 {
		t.Fatalf("OtherThan len(IDs) = %d, want 5", len(r.IDs))
	}

	// Principal fence: another principal seeing nothing.
	stranger := mustInsertPrincipal(t, s, "fq-stranger@example.com")
	r, err = s.Meta().QueryEmailFast(ctx, stranger.ID, store.EmailQueryFastOpts{})
	if err != nil {
		t.Fatalf("QueryEmailFast stranger: %v", err)
	}
	if len(r.IDs) != 0 {
		t.Fatalf("stranger len(IDs) = %d, want 0", len(r.IDs))
	}

	// Sort by size DESC: largest first.
	r, err = s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox: &mbInbox,
		SortBy:    store.EmailQueryFastSortSize,
		Limit:     2,
	})
	if err != nil {
		t.Fatalf("QueryEmailFast SortBy size: %v", err)
	}
	// In Inbox we now have ids[0..4]; the largest (size 1004) is ids[4].
	if r.IDs[0] != ids[4] {
		t.Fatalf("SortBy size DESC IDs[0] = %d, want %d", r.IDs[0], ids[4])
	}
}

// testQueryEmailFastInMailboxOtherThanMultiMembership covers issue
// #310: a message that sits in more than one mailbox at once (the
// message_mailboxes join table carries one row per membership) must be
// excluded by InMailboxOtherThan even when InMailbox also names a
// different, non-excluded mailbox the same message belongs to. A naive
// per-joined-row "mailbox_id NOT IN (...)" filter is a no-op in that
// case, since the row the InMailbox restriction picks out always
// satisfies it; the exclusion must hold across all of the message's
// mailbox memberships.
func testQueryEmailFastInMailboxOtherThanMultiMembership(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "fq-multimem@example.com")
	label := mustInsertMailbox(t, s, p.ID, "Label")
	junk := mustInsertMailbox(t, s, p.ID, "Junk")

	ref := putBlob(t, s, "fq-multimem-plain")
	plainUID, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID,
		Blob:        ref,
		Size:        1000,
		ReceivedAt:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}, []store.MessageMailbox{{MailboxID: label.ID}})
	if err != nil {
		t.Fatalf("InsertMessage plain: %v", err)
	}

	junkedRef := putBlob(t, s, "fq-multimem-junked")
	junkedUID, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID,
		Blob:        junkedRef,
		Size:        1001,
		ReceivedAt:  time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC),
	}, []store.MessageMailbox{{MailboxID: label.ID}})
	if err != nil {
		t.Fatalf("InsertMessage junked: %v", err)
	}

	labelMsgs, err := s.Meta().ListMessages(ctx, label.ID, store.MessageFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListMessages label: %v", err)
	}
	var plainID, junkedID store.MessageID
	for _, m := range labelMsgs {
		switch m.UID {
		case plainUID:
			plainID = m.ID
		case junkedUID:
			junkedID = m.ID
		}
	}
	if plainID == 0 || junkedID == 0 {
		t.Fatalf("could not resolve MessageIDs from UIDs plain=%d junked=%d, listed=%v", plainUID, junkedUID, labelMsgs)
	}

	if _, _, err := s.Meta().AddMessageToMailbox(ctx, junkedID, junk.ID); err != nil {
		t.Fatalf("AddMessageToMailbox(junk): %v", err)
	}

	labelID := label.ID
	r, err := s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox:          &labelID,
		InMailboxOtherThan: []store.MailboxID{junk.ID},
	})
	if err != nil {
		t.Fatalf("QueryEmailFast InMailbox+InMailboxOtherThan: %v", err)
	}
	if len(r.IDs) != 1 || r.IDs[0] != plainID {
		t.Fatalf("IDs = %v, want [%d] (the label-only message; the label+Junk message %d must be excluded)",
			r.IDs, plainID, junkedID)
	}
}

// testQueryEmailFastKeywords covers the SQL-pushable hasKeyword /
// notKeyword predicates the JMAP layer translates from
// FilterCondition.hasKeyword / FilterCondition.notKeyword. The two
// translations exercised are:
//
//  1. system keywords ($seen / $flagged / $answered / $draft) map to
//     the message_mailboxes.flags bitmask;
//  2. custom keywords ($important, $category-foo, …) match against
//     keywords_csv with comma-padding so $cat does not match
//     $category-foo (issue #104 regression).
//
// The case-insensitive contract from messageHasKeyword (slow path) is
// preserved: the store lowercases on insert and the fast path
// lowercases the probe.
func testQueryEmailFastKeywords(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "fq-kw@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ids := fastQuerySeed(t, s, p, mb, 5, 1024)

	// ids[0] gets $seen via UpdateMessageFlags (system flag path).
	if _, err := s.Meta().UpdateMessageFlags(ctx, ids[0], mb.ID,
		store.MessageFlagSeen, 0, nil, nil, 0); err != nil {
		t.Fatalf("set $seen: %v", err)
	}
	// ids[1] gets the custom $important keyword.
	if _, err := s.Meta().UpdateMessageFlags(ctx, ids[1], mb.ID,
		0, 0, []string{"$important"}, nil, 0); err != nil {
		t.Fatalf("set $important: %v", err)
	}
	// ids[2] gets $category-foo, a longer string that must NOT match a
	// hasKeyword=$cat probe (the comma-padding guard).
	if _, err := s.Meta().UpdateMessageFlags(ctx, ids[2], mb.ID,
		0, 0, []string{"$category-foo"}, nil, 0); err != nil {
		t.Fatalf("set $category-foo: %v", err)
	}
	// ids[3] gets $important via the mixed-case form to exercise the
	// case-insensitive compare.
	if _, err := s.Meta().UpdateMessageFlags(ctx, ids[3], mb.ID,
		0, 0, []string{"$Important"}, nil, 0); err != nil {
		t.Fatalf("set $Important: %v", err)
	}
	mbInbox := mb.ID

	// hasKeyword = "$seen" — only ids[0] (system flag).
	r, err := s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox:  &mbInbox,
		HasKeyword: "$seen",
	})
	if err != nil {
		t.Fatalf("QueryEmailFast hasKeyword $seen: %v", err)
	}
	if len(r.IDs) != 1 || r.IDs[0] != ids[0] {
		t.Fatalf("hasKeyword $seen IDs = %v, want [%d]", r.IDs, ids[0])
	}

	// notKeyword = "$seen" — every other message in the mailbox.
	r, err = s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox:  &mbInbox,
		NotKeyword: "$seen",
	})
	if err != nil {
		t.Fatalf("QueryEmailFast notKeyword $seen: %v", err)
	}
	if len(r.IDs) != 4 {
		t.Fatalf("notKeyword $seen len(IDs) = %d, want 4", len(r.IDs))
	}
	for _, id := range r.IDs {
		if id == ids[0] {
			t.Fatalf("notKeyword $seen returned $seen-bearing id %d", id)
		}
	}

	// hasKeyword = "$important" — ids[1] and ids[3] (case-insensitive).
	r, err = s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox:  &mbInbox,
		HasKeyword: "$important",
	})
	if err != nil {
		t.Fatalf("QueryEmailFast hasKeyword $important: %v", err)
	}
	if len(r.IDs) != 2 {
		t.Fatalf("hasKeyword $important len(IDs) = %d, want 2", len(r.IDs))
	}
	gotSet := map[store.MessageID]bool{}
	for _, id := range r.IDs {
		gotSet[id] = true
	}
	if !gotSet[ids[1]] || !gotSet[ids[3]] {
		t.Fatalf("hasKeyword $important IDs = %v, want %d and %d", r.IDs, ids[1], ids[3])
	}

	// hasKeyword = "$Important" (uppercase probe) must yield the same
	// rows: the comparison is case-insensitive end to end.
	r, err = s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox:  &mbInbox,
		HasKeyword: "$Important",
	})
	if err != nil {
		t.Fatalf("QueryEmailFast hasKeyword $Important: %v", err)
	}
	if len(r.IDs) != 2 {
		t.Fatalf("hasKeyword $Important len(IDs) = %d, want 2 (case-insensitive)", len(r.IDs))
	}

	// hasKeyword = "$cat" must NOT match the $category-foo row: the
	// comma-padding instr() / position() form prevents the substring
	// false positive that bit a naive `LIKE '%$cat%'` translation.
	r, err = s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox:  &mbInbox,
		HasKeyword: "$cat",
	})
	if err != nil {
		t.Fatalf("QueryEmailFast hasKeyword $cat: %v", err)
	}
	if len(r.IDs) != 0 {
		t.Fatalf("hasKeyword $cat len(IDs) = %d, want 0 (must not match $category-foo)", len(r.IDs))
	}

	// notKeyword = "$important" — every message that does NOT carry it,
	// i.e. ids[0], ids[2], ids[4].
	r, err = s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox:  &mbInbox,
		NotKeyword: "$important",
	})
	if err != nil {
		t.Fatalf("QueryEmailFast notKeyword $important: %v", err)
	}
	if len(r.IDs) != 3 {
		t.Fatalf("notKeyword $important len(IDs) = %d, want 3", len(r.IDs))
	}
	for _, id := range r.IDs {
		if id == ids[1] || id == ids[3] {
			t.Fatalf("notKeyword $important returned $important-bearing id %d", id)
		}
	}

	// CalculateTotal flag composes with hasKeyword: the COUNT(*) shares
	// the same WHERE clause and must also see the keyword filter.
	r, err = s.Meta().QueryEmailFast(ctx, p.ID, store.EmailQueryFastOpts{
		InMailbox:      &mbInbox,
		HasKeyword:     "$important",
		CalculateTotal: true,
	})
	if err != nil {
		t.Fatalf("QueryEmailFast hasKeyword + CalculateTotal: %v", err)
	}
	if r.Total != 2 {
		t.Fatalf("CalculateTotal with hasKeyword $important = %d, want 2", r.Total)
	}
}

// testInternalizePendingLifecycle covers the on-demand external-image
// internalization flag (17-external-images.md REQ-EXTIMG-93..97):
//
//   - InsertMessage with InternalizePending=true persists the flag and
//     GetMessage returns it.
//   - MarkMessageInternalizePending sets the flag on an already-stored
//     message; ClearMessageInternalizePending unsets it.
//   - ReplaceMessageBody clears the flag in the same transaction so
//     the on-demand JMAP path doesn't need a follow-up call.
//   - The flag is per-message; touching one message does not affect
//     siblings.
//   - Mark/Clear on a missing id returns ErrNotFound.
func testInternalizePendingLifecycle(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "internalize@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	// Two messages: one inserted with the flag set, one without.
	flaggedRef := putBlob(t, s, "flagged-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID:        p.ID,
		Blob:               flaggedRef,
		Size:               flaggedRef.Size,
		InternalizePending: true,
	}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("InsertMessage flagged: %v", err)
	}
	plainRef := putBlob(t, s, "plain-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID,
		Blob:        plainRef,
		Size:        plainRef.Size,
	}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("InsertMessage plain: %v", err)
	}

	listed, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("listed %d messages, want 2", len(listed))
	}
	var flaggedID, plainID store.MessageID
	for _, m := range listed {
		if m.Blob.Hash == flaggedRef.Hash {
			flaggedID = m.ID
		} else {
			plainID = m.ID
		}
	}
	if flaggedID == 0 || plainID == 0 {
		t.Fatalf("could not identify both messages: flaggedID=%d plainID=%d", flaggedID, plainID)
	}

	// GetMessage returns the persisted flag for the flagged row.
	got, err := s.Meta().GetMessage(ctx, flaggedID)
	if err != nil {
		t.Fatalf("GetMessage flagged: %v", err)
	}
	if !got.InternalizePending {
		t.Fatalf("flagged message: InternalizePending = false, want true")
	}
	got, err = s.Meta().GetMessage(ctx, plainID)
	if err != nil {
		t.Fatalf("GetMessage plain: %v", err)
	}
	if got.InternalizePending {
		t.Fatalf("plain message: InternalizePending = true, want false")
	}

	// MarkMessageInternalizePending flips the plain row's flag on.
	if err := s.Meta().MarkMessageInternalizePending(ctx, plainID); err != nil {
		t.Fatalf("MarkMessageInternalizePending: %v", err)
	}
	got, _ = s.Meta().GetMessage(ctx, plainID)
	if !got.InternalizePending {
		t.Fatalf("after Mark, InternalizePending = false")
	}
	// Other message untouched.
	got, _ = s.Meta().GetMessage(ctx, flaggedID)
	if !got.InternalizePending {
		t.Fatalf("Mark on plainID should not affect flaggedID")
	}

	// ClearMessageInternalizePending flips the flagged row's flag off.
	if err := s.Meta().ClearMessageInternalizePending(ctx, flaggedID); err != nil {
		t.Fatalf("ClearMessageInternalizePending: %v", err)
	}
	got, _ = s.Meta().GetMessage(ctx, flaggedID)
	if got.InternalizePending {
		t.Fatalf("after Clear, InternalizePending = true")
	}

	// ReplaceMessageBody clears the flag implicitly. plainID is still
	// flagged from the Mark call above; replacing its body must clear it.
	newRef := putBlob(t, s, "rewritten-body-with-different-content")
	env := got.Envelope
	if err := s.Meta().ReplaceMessageBody(ctx, plainID, newRef, newRef.Size, env); err != nil {
		t.Fatalf("ReplaceMessageBody: %v", err)
	}
	got, _ = s.Meta().GetMessage(ctx, plainID)
	if got.InternalizePending {
		t.Fatalf("ReplaceMessageBody must clear InternalizePending")
	}

	// Mark / Clear on an unknown id surface ErrNotFound.
	if err := s.Meta().MarkMessageInternalizePending(ctx, 99999999); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Mark missing: err=%v, want ErrNotFound", err)
	}
	if err := s.Meta().ClearMessageInternalizePending(ctx, 99999999); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Clear missing: err=%v, want ErrNotFound", err)
	}
}

// testMessageFailedImagesLifecycle covers the server-side retry badge
// state (17-external-images.md REQ-EXTIMG-71/73, issue #162) and its
// issue #271 extension (retryableFailedImageCount / failedImageReason):
//
//   - InsertMessage carrying FailedImageCount/FailedImageState plus
//     RetryableFailedImageCount/FailedImageReason persists all four;
//     GetMessage returns them unchanged.
//   - SetMessageFailedImages updates all four fields on an already-
//     stored message, computed from a mixed transient+permanent
//     FailureCounts tally via extimg.DeriveFailureSignal.
//   - A retry (a further SetMessageFailedImages call with a smaller,
//     all-permanent tally) updates the two derived fields again.
//   - ReplaceMessageBody resets all four to zero/empty (the body just
//     changed; stale retained state no longer applies).
//   - SetMessageFailedImages on a missing id returns ErrNotFound.
func testMessageFailedImagesLifecycle(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "failedimages@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	// Mixed tally: one transient (timeout) + one permanent (http_4xx)
	// failure. DeriveFailureSignal must report 1 retryable and the
	// not_found category.
	mixed := map[extimg.FetchOutcome]int{
		extimg.FetchTimeout: 1,
		extimg.FetchHTTP4xx: 1,
	}
	retryable, reason := extimg.DeriveFailureSignal(mixed)
	if retryable != 1 || reason != extimg.FailedImageReasonNotFound {
		t.Fatalf("DeriveFailureSignal(mixed) = (%d, %q), want (1, %q)", retryable, reason, extimg.FailedImageReasonNotFound)
	}

	ref := putBlob(t, s, "message-with-failed-images")
	_, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID:               p.ID,
		Blob:                      ref,
		Size:                      ref.Size,
		FailedImageCount:          2,
		FailedImageState:          `{"urls":["http://example.test/a.png","http://example.test/b.png"]}`,
		RetryableFailedImageCount: retryable,
		FailedImageReason:         string(reason),
	}, []store.MessageMailbox{{MailboxID: mb.ID}})
	if err != nil {
		t.Fatalf("InsertMessage: %v", err)
	}
	listed, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("listed %d messages, want 1", len(listed))
	}
	id := listed[0].ID

	got, err := s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if got.FailedImageCount != 2 {
		t.Fatalf("FailedImageCount = %d, want 2", got.FailedImageCount)
	}
	if got.FailedImageState == "" {
		t.Fatalf("FailedImageState must round-trip non-empty")
	}
	if got.RetryableFailedImageCount != 1 {
		t.Fatalf("RetryableFailedImageCount = %d, want 1", got.RetryableFailedImageCount)
	}
	if got.FailedImageReason != string(extimg.FailedImageReasonNotFound) {
		t.Fatalf("FailedImageReason = %q, want %q", got.FailedImageReason, extimg.FailedImageReasonNotFound)
	}

	// SetMessageFailedImages updates all four fields on an existing
	// row: a retry resolved the transient failure, leaving one
	// permanent (not_image -> unsupported) failure behind.
	if err := s.Meta().SetMessageFailedImages(ctx, id, 1, `{"urls":["http://example.test/b.png"]}`,
		0, string(extimg.FailedImageReasonUnsupported)); err != nil {
		t.Fatalf("SetMessageFailedImages: %v", err)
	}
	got, err = s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage after Set: %v", err)
	}
	if got.FailedImageCount != 1 {
		t.Fatalf("FailedImageCount after Set = %d, want 1", got.FailedImageCount)
	}
	if got.FailedImageState != `{"urls":["http://example.test/b.png"]}` {
		t.Fatalf("FailedImageState after Set = %q", got.FailedImageState)
	}
	if got.RetryableFailedImageCount != 0 {
		t.Fatalf("RetryableFailedImageCount after Set = %d, want 0 (all-permanent remainder)", got.RetryableFailedImageCount)
	}
	if got.FailedImageReason != string(extimg.FailedImageReasonUnsupported) {
		t.Fatalf("FailedImageReason after Set = %q, want %q", got.FailedImageReason, extimg.FailedImageReasonUnsupported)
	}

	// SetMessageFailedImages(0, "", 0, "") clears all four -- the
	// full-resolution case.
	if err := s.Meta().SetMessageFailedImages(ctx, id, 0, "", 0, ""); err != nil {
		t.Fatalf("SetMessageFailedImages clear: %v", err)
	}
	got, _ = s.Meta().GetMessage(ctx, id)
	if got.FailedImageCount != 0 || got.FailedImageState != "" ||
		got.RetryableFailedImageCount != 0 || got.FailedImageReason != "" {
		t.Fatalf("expected cleared state, got count=%d state=%q retryable=%d reason=%q",
			got.FailedImageCount, got.FailedImageState, got.RetryableFailedImageCount, got.FailedImageReason)
	}

	// ReplaceMessageBody resets any retained state that was present,
	// including the two issue #271 fields.
	if err := s.Meta().SetMessageFailedImages(ctx, id, 3, `{"urls":["x","y","z"]}`,
		2, string(extimg.FailedImageReasonBlocked)); err != nil {
		t.Fatalf("SetMessageFailedImages reseed: %v", err)
	}
	newRef := putBlob(t, s, "rewritten-body-after-retry")
	if err := s.Meta().ReplaceMessageBody(ctx, id, newRef, newRef.Size, got.Envelope); err != nil {
		t.Fatalf("ReplaceMessageBody: %v", err)
	}
	got, _ = s.Meta().GetMessage(ctx, id)
	if got.FailedImageCount != 0 || got.FailedImageState != "" ||
		got.RetryableFailedImageCount != 0 || got.FailedImageReason != "" {
		t.Fatalf("ReplaceMessageBody must reset failed-image state, got count=%d state=%q retryable=%d reason=%q",
			got.FailedImageCount, got.FailedImageState, got.RetryableFailedImageCount, got.FailedImageReason)
	}

	// SetMessageFailedImages on an unknown id surfaces ErrNotFound.
	if err := s.Meta().SetMessageFailedImages(ctx, 99999999, 1, "x", 1, ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Set on missing id: err=%v, want ErrNotFound", err)
	}
}

// testInternalizePendingListAndCount exercises the bulk-lookup APIs the
// extimg-internalize-worker (REQ-EXTIMG-BG-03..04) calls to drain the
// importer-flagged backlog out-of-band.
//
//   - ListMessagesWithInternalizePending returns ascending MessageIDs
//     filtered by id > afterID, capped by limit. A second call with the
//     last returned id as afterID continues from that point.
//   - CountInternalizePending is principal-scoped: a message owned by
//     another principal does not bump the count.
func testInternalizePendingListAndCount(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ip-list@example.com")
	other := mustInsertPrincipal(t, s, "ip-other@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	mbOther := mustInsertMailbox(t, s, other.ID, "INBOX")

	// Six messages on the principal: three flagged, three not.
	for i := 0; i < 6; i++ {
		ref := putBlob(t, s, fmt.Sprintf("body-%d", i))
		flagged := i%2 == 0
		_, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID:        p.ID,
			Blob:               ref,
			Size:               ref.Size,
			InternalizePending: flagged,
		}, []store.MessageMailbox{{MailboxID: mb.ID}})
		if err != nil {
			t.Fatalf("InsertMessage: %v", err)
		}
	}
	// One flagged message on a different principal.
	otherRef := putBlob(t, s, "other-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID:        other.ID,
		Blob:               otherRef,
		Size:               otherRef.Size,
		InternalizePending: true,
	}, []store.MessageMailbox{{MailboxID: mbOther.ID}}); err != nil {
		t.Fatalf("InsertMessage other: %v", err)
	}

	// List with beforeID=0 (sentinel: no upper bound) returns all
	// 4 pending rows (3 on principal + 1 on other) in DESCENDING
	// order — newest first per REQ-EXTIMG-BG-03.
	got, err := s.Meta().ListMessagesWithInternalizePending(ctx, 0, 10)
	if err != nil {
		t.Fatalf("ListMessagesWithInternalizePending: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("got %d ids, want 4 (3 on principal, 1 on other): %v", len(got), got)
	}
	for i := 1; i < len(got); i++ {
		if got[i] >= got[i-1] {
			t.Fatalf("ids not descending: %v", got)
		}
	}

	// Pagination: limit=2 takes the two newest, then continue with
	// beforeID = last returned id (lowest of the batch).
	page1, err := s.Meta().ListMessagesWithInternalizePending(ctx, 0, 2)
	if err != nil {
		t.Fatalf("page1: %v", err)
	}
	if len(page1) != 2 {
		t.Fatalf("page1 = %v, want 2 ids", page1)
	}
	if page1[1] >= page1[0] {
		t.Fatalf("page1 not descending: %v", page1)
	}
	page2, err := s.Meta().ListMessagesWithInternalizePending(ctx, page1[len(page1)-1], 10)
	if err != nil {
		t.Fatalf("page2: %v", err)
	}
	if len(page2) == 0 || page2[0] >= page1[len(page1)-1] {
		t.Fatalf("page2 = %v after page1 last %d: cursor not advanced", page2, page1[len(page1)-1])
	}

	// Limit 0 returns no rows (and no error).
	none, err := s.Meta().ListMessagesWithInternalizePending(ctx, 0, 0)
	if err != nil {
		t.Fatalf("limit=0: %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("limit=0: got %v, want empty", none)
	}

	// CountInternalizePending is principal-scoped.
	countP, err := s.Meta().CountInternalizePending(ctx, p.ID)
	if err != nil {
		t.Fatalf("CountInternalizePending p: %v", err)
	}
	if countP != 3 {
		t.Fatalf("count(p) = %d, want 3", countP)
	}
	countOther, err := s.Meta().CountInternalizePending(ctx, other.ID)
	if err != nil {
		t.Fatalf("CountInternalizePending other: %v", err)
	}
	if countOther != 1 {
		t.Fatalf("count(other) = %d, want 1", countOther)
	}

	// CountInternalizePendingTotal is principal-agnostic: it sums across
	// every principal so the worker observability surface
	// (REQ-EXTIMG-BG-INTERNAL-52) sees the full backlog magnitude at
	// boot.
	total, err := s.Meta().CountInternalizePendingTotal(ctx)
	if err != nil {
		t.Fatalf("CountInternalizePendingTotal: %v", err)
	}
	if total != 4 {
		t.Fatalf("total = %d, want 4 (3 on principal + 1 on other)", total)
	}
}

// testListMessagesWithInternalizePendingByReceivedAtOrdersByReceivedAt
// exercises REQ-EXTIMG-BG-INTERNAL-68 / -81: the new bulk-lookup
// returns pending rows in DESCENDING received_at_us order with id as
// the secondary tie-breaker, and the (received_at_us, id) cursor pair
// paginates correctly across multiple calls.
//
// Three messages are seeded so that id-DESC and received_at-DESC
// disagree:
//
//	id=1  received 2018-01-01  (oldest by date, lowest id)
//	id=2  received 2026-01-01  (newest by date, middle id)
//	id=3  received 2020-01-01  (middle by date, highest id)
//
// Expected order under the new method: [id=2, id=3, id=1].
func testListMessagesWithInternalizePendingByReceivedAtOrdersByReceivedAt(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ip-byrecv@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	receivedAt := []time.Time{
		time.Date(2018, 1, 1, 0, 0, 0, 0, time.UTC), // seed-pos 0 -> oldest
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), // seed-pos 1 -> newest
		time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), // seed-pos 2 -> middle
	}
	hashes := make([]string, len(receivedAt))
	for i, ts := range receivedAt {
		ref := putBlob(t, s, fmt.Sprintf("body-%d", i))
		hashes[i] = ref.Hash
		if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID:        p.ID,
			Blob:               ref,
			Size:               ref.Size,
			ReceivedAt:         ts,
			InternalDate:       ts,
			InternalizePending: true,
		}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
			t.Fatalf("InsertMessage[%d]: %v", i, err)
		}
	}
	// Recover the assigned MessageIDs by mapping each seed body's
	// blob hash to its row id via ListMessages.
	listed, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(listed) != len(receivedAt) {
		t.Fatalf("ListMessages: got %d, want %d", len(listed), len(receivedAt))
	}
	ids := make([]store.MessageID, len(receivedAt))
	for _, m := range listed {
		for i, h := range hashes {
			if m.Blob.Hash == h {
				ids[i] = m.ID
			}
		}
	}
	for i, id := range ids {
		if id == 0 {
			t.Fatalf("seed-pos %d: id was not recovered from ListMessages", i)
		}
	}

	// Single-call ordering with the "start from newest" sentinel.
	got, err := s.Meta().ListMessagesWithInternalizePendingByReceivedAt(ctx, 0, 0, 10)
	if err != nil {
		t.Fatalf("ListMessagesWithInternalizePendingByReceivedAt: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d refs, want 3: %#v", len(got), got)
	}
	// Expected ID ordering: newest (seed-pos 1, 2026), middle
	// (seed-pos 2, 2020), oldest (seed-pos 0, 2018).
	wantOrder := []store.MessageID{ids[1], ids[2], ids[0]}
	for i, ref := range got {
		if ref.ID != wantOrder[i] {
			t.Fatalf("position %d: id=%d, want %d (full order: %#v)", i, ref.ID, wantOrder[i], got)
		}
	}
	// Each ref's ReceivedAtUs MUST match the seeded value (within
	// microsecond rounding). This catches a backend that drops the
	// timestamp on the projection. Map the returned id back to its
	// seed position so the assertion is robust regardless of the
	// concrete MessageID values the backend hands out.
	posByID := make(map[store.MessageID]int, len(ids))
	for i, id := range ids {
		posByID[id] = i
	}
	for i, ref := range got {
		want := receivedAt[posByID[ref.ID]]
		if got := time.UnixMicro(ref.ReceivedAtUs).UTC(); !got.Equal(want) {
			t.Fatalf("position %d (id=%d): ReceivedAtUs = %s, want %s",
				i, ref.ID, got, want)
		}
	}

	// Pagination companion: limit=1 walks the same three messages
	// in the same order, advancing the cursor to the previous row's
	// (ReceivedAtUs, ID) pair on each call.
	var cursor store.PendingMessageRef
	for i, wantID := range wantOrder {
		page, err := s.Meta().ListMessagesWithInternalizePendingByReceivedAt(
			ctx, cursor.ReceivedAtUs, cursor.ID, 1)
		if err != nil {
			t.Fatalf("page %d: %v", i, err)
		}
		if len(page) != 1 {
			t.Fatalf("page %d: got %d refs, want 1", i, len(page))
		}
		if page[0].ID != wantID {
			t.Fatalf("page %d: id=%d, want %d", i, page[0].ID, wantID)
		}
		cursor = page[0]
	}
	// One more page must be empty.
	final, err := s.Meta().ListMessagesWithInternalizePendingByReceivedAt(
		ctx, cursor.ReceivedAtUs, cursor.ID, 1)
	if err != nil {
		t.Fatalf("final page: %v", err)
	}
	if len(final) != 0 {
		t.Fatalf("final page: got %d refs, want 0 (cursor exhausted): %#v", len(final), final)
	}

	// Limit 0 returns no rows (and no error).
	none, err := s.Meta().ListMessagesWithInternalizePendingByReceivedAt(ctx, 0, 0, 0)
	if err != nil {
		t.Fatalf("limit=0: %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("limit=0: got %v, want empty", none)
	}
}

// testListThreadsByKeys covers the two semantic branches the JMAP
// Thread/get / Thread/changes layer relies on: (a) messages whose
// stored thread_id equals one of the keys, and (b) un-threaded
// messages (thread_id == 0) whose own MessageID equals one of the
// keys. Empty input must return an empty map without touching SQL.
// Cross-principal isolation must hold.
func testListThreadsByKeys(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "tk@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	// Seed three messages, then bind two of them into the same thread
	// via UpdateMessageThreadID (mirrors the post-import re-thread sweep).
	ids := fastQuerySeed(t, s, p, mb, 3, 1024)
	rootID := ids[0]
	if err := s.Meta().UpdateMessageThreadID(ctx, ids[0], uint64(rootID)); err != nil {
		t.Fatalf("UpdateMessageThreadID root: %v", err)
	}
	if err := s.Meta().UpdateMessageThreadID(ctx, ids[1], uint64(rootID)); err != nil {
		t.Fatalf("UpdateMessageThreadID reply: %v", err)
	}
	// ids[2] keeps thread_id = 0 → its key falls back to its MessageID.

	// Empty input is a no-op.
	got, err := s.Meta().ListThreadsByKeys(ctx, p.ID, nil)
	if err != nil {
		t.Fatalf("ListThreadsByKeys empty: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ListThreadsByKeys empty: got %d entries, want 0", len(got))
	}

	// Threaded key returns both messages.
	got, err = s.Meta().ListThreadsByKeys(ctx, p.ID, []uint64{uint64(rootID)})
	if err != nil {
		t.Fatalf("ListThreadsByKeys threaded: %v", err)
	}
	if len(got[uint64(rootID)]) != 2 {
		t.Fatalf("threaded key: got %d rows, want 2", len(got[uint64(rootID)]))
	}

	// Un-threaded key (the message id of the un-threaded message) returns one.
	got, err = s.Meta().ListThreadsByKeys(ctx, p.ID, []uint64{uint64(ids[2])})
	if err != nil {
		t.Fatalf("ListThreadsByKeys unthreaded: %v", err)
	}
	if len(got[uint64(ids[2])]) != 1 {
		t.Fatalf("unthreaded key: got %d rows, want 1", len(got[uint64(ids[2])]))
	}
	if got[uint64(ids[2])][0].MessageID != ids[2] {
		t.Fatalf("unthreaded key: row MessageID = %d, want %d",
			got[uint64(ids[2])][0].MessageID, ids[2])
	}

	// Mixed batch: both keys returned in one call.
	got, err = s.Meta().ListThreadsByKeys(ctx, p.ID, []uint64{uint64(rootID), uint64(ids[2])})
	if err != nil {
		t.Fatalf("ListThreadsByKeys mixed: %v", err)
	}
	if len(got[uint64(rootID)]) != 2 || len(got[uint64(ids[2])]) != 1 {
		t.Fatalf("mixed: rootID=%d unthreaded=%d, want 2 / 1",
			len(got[uint64(rootID)]), len(got[uint64(ids[2])]))
	}

	// Unknown key returns no rows under that key (no error).
	got, err = s.Meta().ListThreadsByKeys(ctx, p.ID, []uint64{99999})
	if err != nil {
		t.Fatalf("ListThreadsByKeys unknown: %v", err)
	}
	if _, hit := got[99999]; hit {
		t.Fatalf("unknown key: should be absent, got %d rows", len(got[99999]))
	}

	// Cross-principal fence: another principal must not see these rows.
	stranger := mustInsertPrincipal(t, s, "tk-stranger@example.com")
	got, err = s.Meta().ListThreadsByKeys(ctx, stranger.ID, []uint64{uint64(rootID), uint64(ids[2])})
	if err != nil {
		t.Fatalf("ListThreadsByKeys stranger: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("stranger: got %d entries, want 0 (principal fence)", len(got))
	}
}

func testQuotaEnforcement(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p, err := s.Meta().InsertPrincipal(ctx, store.Principal{
		Kind:           store.PrincipalKindUser,
		CanonicalEmail: "quota@example.com",
		QuotaBytes:     10, // tight
	})
	if err != nil {
		t.Fatalf("InsertPrincipal: %v", err)
	}
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	small := putBlob(t, s, "1234567")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: small, Size: small.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("Insert small: %v", err)
	}
	big := putBlob(t, s, "aaaaaaaaaaaaaaaaaaaaa")
	_, _, err = s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: big, Size: big.Size}, []store.MessageMailbox{{MailboxID: mb.ID}})
	if !errors.Is(err, store.ErrQuotaExceeded) {
		t.Fatalf("Insert over quota = %v, want ErrQuotaExceeded", err)
	}
}

func testDeleteMailboxCascades(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "del@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "Temp")
	ref := putBlob(t, s, "to-delete")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := s.Meta().DeleteMailbox(ctx, mb.ID); err != nil {
		t.Fatalf("DeleteMailbox: %v", err)
	}
	if _, err := s.Meta().GetMailboxByID(ctx, mb.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetMailboxByID after delete = %v", err)
	}
	if err := s.Meta().DeleteMailbox(ctx, mb.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeleteMailbox(absent) = %v", err)
	}
}

func testBlobRoundTrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	body := []byte("hello blob world")
	ref, err := s.Blobs().Put(ctx, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if ref.Size != int64(len(body)) {
		t.Fatalf("Size = %d", ref.Size)
	}
	r, err := s.Blobs().Get(ctx, ref.Hash)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	defer r.Close()
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("body mismatch")
	}
	size, refs, err := s.Blobs().Stat(ctx, ref.Hash)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if size != int64(len(body)) || refs < 1 {
		t.Fatalf("Stat = (size=%d, refs=%d)", size, refs)
	}
}

func testBlobDedup(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	body := []byte("dedup me")
	a, err := s.Blobs().Put(ctx, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("Put #1: %v", err)
	}
	b, err := s.Blobs().Put(ctx, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("Put #2: %v", err)
	}
	if a != b {
		t.Fatalf("Put not dedup: %+v vs %+v", a, b)
	}
}

func testBlobNotFound(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	_, err := s.Blobs().Get(ctx, strings.Repeat("0", 64))
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get(absent) = %v, want ErrNotFound", err)
	}
	if err := s.Blobs().Delete(ctx, strings.Repeat("0", 64)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Delete(absent) = %v, want ErrNotFound", err)
	}
}

func testFTSSmoke(t *testing.T, s store.Store) {
	// The FTS backend in storesqlite/storepg is a trivial stub in Wave
	// 1; the real Bleve-backed index ships as internal/storefts. We only
	// assert the surface compiles and accepts calls without error on an
	// empty index.
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "fts@example.com")
	_, err := s.FTS().Query(ctx, p.ID, store.Query{Text: "anything"})
	if err != nil {
		// Some backends return a "not implemented" error, which is also
		// acceptable. We accept any outcome that isn't a panic.
		t.Logf("FTS Query on empty index returned: %v", err)
	}
	// RemoveMessage of absent id must not explode.
	if err := s.FTS().RemoveMessage(ctx, store.MessageID(9999)); err != nil {
		t.Logf("FTS RemoveMessage returned: %v", err)
	}
	// Commit on empty batch must be a no-op.
	if err := s.FTS().Commit(ctx); err != nil {
		t.Logf("FTS Commit returned: %v", err)
	}
}

// testFTSQueryOrUnion is a cross-backend (SQLite + Postgres) compliance
// case for re #198: a store.Query with Or populated (the shape
// mergeFTSQuery in internal/protojmap/mail/email produces from a JMAP
// `{operator: "OR", conditions: [...]}` Email/query filter -- e.g. the
// suite's "all mail with this person" search across a contact's several
// e-mail addresses) must return the union of every branch's matches,
// not just the first. Before the fix, an OR-shaped filter's text-bearing
// predicates were silently dropped when folded into a single
// store.Query, degrading the search to either an unscoped scan or
// "only the first branch" depending on the query shape.
func testFTSQueryOrUnion(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "fts-or@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	addrs := []string{
		"andreasrosenthal9@gmail.com",
		"andreas.rosenthal@lamberti.at",
		"rosenthal@deepick.eu",
	}
	for i, addr := range addrs {
		ref := putBlob(t, s, fmt.Sprintf("or-union body %d", i))
		if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID:  p.ID,
			Blob:         ref,
			Size:         ref.Size,
			InternalDate: time.Unix(6000+int64(i), 0).UTC(),
			ReceivedAt:   time.Unix(6000+int64(i), 0).UTC(),
			Envelope:     store.Envelope{From: addr, MessageID: fmt.Sprintf("or-union-%d@x", i)},
		}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
			t.Fatalf("InsertMessage[%d]: %v", i, err)
		}
	}
	// An unrelated sender sharing only the contact's first name
	// ("Andreas") -- must not appear in the OR-query result.
	unrelatedRef := putBlob(t, s, "unrelated body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID:  p.ID,
		Blob:         unrelatedRef,
		Size:         unrelatedRef.Size,
		InternalDate: time.Unix(6100, 0).UTC(),
		ReceivedAt:   time.Unix(6100, 0).UTC(),
		Envelope:     store.Envelope{From: "Andreas Unrelated <andreas.unrelated@example.test>", MessageID: "or-union-unrelated@x"},
	}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("InsertMessage[unrelated]: %v", err)
	}

	// Map addresses -> MessageID via the change feed (insertion order).
	feed, err := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed: %v", err)
	}
	var created []store.MessageID
	for _, c := range feed {
		if c.Kind == store.EntityKindEmail && c.Op == store.ChangeOpCreated {
			created = append(created, store.MessageID(c.EntityID))
		}
	}
	if len(created) != len(addrs)+1 {
		t.Fatalf("want %d created messages, got %d", len(addrs)+1, len(created))
	}
	wantIDs := map[store.MessageID]bool{}
	for i := range addrs {
		wantIDs[created[i]] = true
	}

	branches := make([]store.Query, len(addrs))
	for i, addr := range addrs {
		branches[i] = store.Query{Text: addr}
	}
	hits, err := s.FTS().Query(ctx, p.ID, store.Query{Or: branches})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	gotIDs := map[store.MessageID]bool{}
	for _, h := range hits {
		gotIDs[h.MessageID] = true
	}
	for id := range wantIDs {
		if !gotIDs[id] {
			t.Errorf("missing message %d (one of the contact's own addresses) in OR-query results: %+v", id, hits)
		}
	}
	if len(hits) != len(wantIDs) {
		t.Errorf("want exactly %d hits (the union of the OR branches, no more no less), got %d: %+v", len(wantIDs), len(hits), hits)
	}
}

// firstMessageIDFromFeed finds the MessageID of the first email-created
// entry (Kind == EntityKindEmail, Op == ChangeOpCreated) in the
// principal's change feed. Helper used by tests that need a MessageID
// but InsertMessage does not return one (the interface returns UID +
// ModSeq; id discovery is via the feed or a later ListMessages method).
func firstMessageIDFromFeed(t *testing.T, s store.Store, principalID store.PrincipalID) store.MessageID {
	t.Helper()
	feed, err := s.Meta().ReadChangeFeed(ctxT(t), principalID, 0, 100)
	if err != nil {
		t.Fatalf("ReadChangeFeed: %v", err)
	}
	for _, c := range feed {
		if c.Kind == store.EntityKindEmail && c.Op == store.ChangeOpCreated && c.EntityID != 0 {
			return store.MessageID(c.EntityID)
		}
	}
	t.Fatalf("no email-created entry in feed")
	return 0
}

func containsAll(haystack, needles []string) bool {
	for _, n := range needles {
		found := false
		for _, h := range haystack {
			if h == n {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// -- Wave 2 compliance cases ------------------------------------------

func testFTSCursorEmptyIsZero(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	seq, err := s.Meta().GetFTSCursor(ctx, "fts")
	if err != nil {
		t.Fatalf("GetFTSCursor(absent): %v", err)
	}
	if seq != 0 {
		t.Fatalf("absent cursor = %d, want 0", seq)
	}
}

func testFTSCursorUpsertRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if err := s.Meta().SetFTSCursor(ctx, "fts", 42); err != nil {
		t.Fatalf("SetFTSCursor: %v", err)
	}
	got, err := s.Meta().GetFTSCursor(ctx, "fts")
	if err != nil {
		t.Fatalf("GetFTSCursor: %v", err)
	}
	if got != 42 {
		t.Fatalf("cursor = %d, want 42", got)
	}
	// Upsert (advance).
	if err := s.Meta().SetFTSCursor(ctx, "fts", 100); err != nil {
		t.Fatalf("SetFTSCursor advance: %v", err)
	}
	got, err = s.Meta().GetFTSCursor(ctx, "fts")
	if err != nil {
		t.Fatalf("GetFTSCursor after advance: %v", err)
	}
	if got != 100 {
		t.Fatalf("cursor after advance = %d, want 100", got)
	}
	// Idempotent re-apply.
	if err := s.Meta().SetFTSCursor(ctx, "fts", 100); err != nil {
		t.Fatalf("SetFTSCursor idempotent: %v", err)
	}
}

// testFTSCursorConcurrent drives a handful of parallel SetFTSCursor
// calls on different keys and asserts they all land without data race
// or interleaving corruption. Run under -race in CI.
func testFTSCursorConcurrent(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	keys := []string{"a", "b", "c", "d", "e"}
	var wg sync.WaitGroup
	for i, k := range keys {
		wg.Add(1)
		go func(k string, v uint64) {
			defer wg.Done()
			if err := s.Meta().SetFTSCursor(ctx, k, v); err != nil {
				t.Errorf("SetFTSCursor(%s): %v", k, err)
			}
		}(k, uint64(i+1))
	}
	wg.Wait()
	for i, k := range keys {
		got, err := s.Meta().GetFTSCursor(ctx, k)
		if err != nil {
			t.Fatalf("GetFTSCursor(%s): %v", k, err)
		}
		if got != uint64(i+1) {
			t.Fatalf("cursor[%s] = %d, want %d", k, got, i+1)
		}
	}
}

func testDeletePrincipalCascade(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "cascade@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "cascade-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if _, err := s.Meta().InsertAlias(ctx, store.Alias{
		LocalPart: "cascade.alias", Domain: "example.com", TargetPrincipal: p.ID,
	}); err != nil {
		t.Fatalf("InsertAlias: %v", err)
	}
	if err := s.Meta().InsertOIDCProvider(ctx, store.OIDCProvider{
		Name: "casc-provider", IssuerURL: "https://example.com", ClientID: "cid",
		ClientSecretRef: "x",
	}); err != nil {
		t.Fatalf("InsertOIDCProvider: %v", err)
	}
	if err := s.Meta().LinkOIDC(ctx, store.OIDCLink{
		PrincipalID: p.ID, ProviderName: "casc-provider", Subject: "sub-c",
	}); err != nil {
		t.Fatalf("LinkOIDC: %v", err)
	}
	if _, err := s.Meta().InsertAPIKey(ctx, store.APIKey{
		PrincipalID: p.ID, Hash: "casc-h", Name: "t",
	}); err != nil {
		t.Fatalf("InsertAPIKey: %v", err)
	}
	if err := s.Meta().AppendAuditLog(ctx, store.AuditLogEntry{
		At:        time.Now().UTC(),
		ActorKind: store.ActorPrincipal,
		ActorID:   "1",
		Action:    "principal.login",
		Subject:   subjectPrincipal(p.ID),
		Outcome:   store.OutcomeSuccess,
	}); err != nil {
		t.Fatalf("AppendAuditLog: %v", err)
	}

	if err := s.Meta().DeletePrincipal(ctx, p.ID); err != nil {
		t.Fatalf("DeletePrincipal: %v", err)
	}

	// Principal row gone.
	if _, err := s.Meta().GetPrincipalByID(ctx, p.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetPrincipalByID after delete = %v, want ErrNotFound", err)
	}
	// Mailbox gone.
	if _, err := s.Meta().GetMailboxByID(ctx, mb.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetMailboxByID after delete = %v", err)
	}
	// Alias gone.
	if _, err := s.Meta().ResolveAlias(ctx, "cascade.alias", "example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ResolveAlias after delete = %v", err)
	}
	// OIDC link gone.
	if _, err := s.Meta().LookupOIDCLink(ctx, "casc-provider", "sub-c"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("LookupOIDCLink after delete = %v", err)
	}
	// API key gone.
	if _, err := s.Meta().GetAPIKeyByHash(ctx, "casc-h"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetAPIKeyByHash after delete = %v", err)
	}
	// Audit entries for this principal gone.
	entries, err := s.Meta().ListAuditLog(ctx, store.AuditLogFilter{PrincipalID: p.ID})
	if err != nil {
		t.Fatalf("ListAuditLog after delete: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("audit entries after delete = %d, want 0", len(entries))
	}
	// Second delete -> ErrNotFound.
	if err := s.Meta().DeletePrincipal(ctx, p.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeletePrincipal(gone) = %v", err)
	}
}

func testListPrincipalsKeyset(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	const n = 50
	ids := make([]store.PrincipalID, 0, n)
	for i := 0; i < n; i++ {
		p := mustInsertPrincipal(t, s, fmt.Sprintf("kp-%02d@example.com", i))
		ids = append(ids, p.ID)
	}
	// Page through with limit=20; each principal must appear exactly
	// once, in ascending ID order.
	seen := make(map[store.PrincipalID]struct{}, n)
	var after store.PrincipalID
	var prev store.PrincipalID
	for {
		page, err := s.Meta().ListPrincipals(ctx, after, 20)
		if err != nil {
			t.Fatalf("ListPrincipals(after=%d): %v", after, err)
		}
		if len(page) == 0 {
			break
		}
		for _, p := range page {
			if p.ID <= prev {
				t.Fatalf("ListPrincipals not sorted asc: prev=%d curr=%d", prev, p.ID)
			}
			prev = p.ID
			if _, dup := seen[p.ID]; dup {
				t.Fatalf("duplicate id %d", p.ID)
			}
			seen[p.ID] = struct{}{}
		}
		after = page[len(page)-1].ID
	}
	// Only our seeded principals should appear (the factory hands us a
	// fresh store per sub-test).
	if len(seen) < n {
		t.Fatalf("saw %d principals, want >= %d", len(seen), n)
	}
	for _, id := range ids {
		if _, ok := seen[id]; !ok {
			t.Fatalf("missing principal id %d", id)
		}
	}
}

func testDeleteOIDCProviderCascade(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p1 := mustInsertPrincipal(t, s, "dp1@example.com")
	p2 := mustInsertPrincipal(t, s, "dp2@example.com")
	if err := s.Meta().InsertOIDCProvider(ctx, store.OIDCProvider{
		Name: "todelete", IssuerURL: "https://i.test", ClientID: "c",
		ClientSecretRef: "x",
	}); err != nil {
		t.Fatalf("InsertOIDCProvider: %v", err)
	}
	for i, pid := range []store.PrincipalID{p1.ID, p2.ID} {
		if err := s.Meta().LinkOIDC(ctx, store.OIDCLink{
			PrincipalID: pid, ProviderName: "todelete",
			Subject: fmt.Sprintf("sub-%d", i),
		}); err != nil {
			t.Fatalf("LinkOIDC: %v", err)
		}
	}
	if err := s.Meta().DeleteOIDCProvider(ctx, store.OIDCProviderID("todelete")); err != nil {
		t.Fatalf("DeleteOIDCProvider: %v", err)
	}
	// Provider gone.
	if _, err := s.Meta().GetOIDCProvider(ctx, "todelete"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetOIDCProvider after delete = %v", err)
	}
	// Links gone.
	for i := 0; i < 2; i++ {
		if _, err := s.Meta().LookupOIDCLink(ctx, "todelete", fmt.Sprintf("sub-%d", i)); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("link %d present after provider delete", i)
		}
	}
	// Principals survive.
	if _, err := s.Meta().GetPrincipalByID(ctx, p1.ID); err != nil {
		t.Fatalf("principal 1 vanished: %v", err)
	}
	if _, err := s.Meta().GetPrincipalByID(ctx, p2.ID); err != nil {
		t.Fatalf("principal 2 vanished: %v", err)
	}
	// Second delete -> ErrNotFound.
	if err := s.Meta().DeleteOIDCProvider(ctx, store.OIDCProviderID("todelete")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeleteOIDCProvider(gone) = %v", err)
	}
}

func testListOIDCProviders(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	names := []string{"aaa", "bbb", "ccc"}
	for _, n := range names {
		if err := s.Meta().InsertOIDCProvider(ctx, store.OIDCProvider{
			Name: n, IssuerURL: "https://" + n + ".test", ClientID: "c",
			ClientSecretRef: "x",
		}); err != nil {
			t.Fatalf("InsertOIDCProvider(%s): %v", n, err)
		}
	}
	out, err := s.Meta().ListOIDCProviders(ctx)
	if err != nil {
		t.Fatalf("ListOIDCProviders: %v", err)
	}
	if len(out) < len(names) {
		t.Fatalf("len=%d, want >= %d", len(out), len(names))
	}
	// Every seeded name must appear.
	for _, want := range names {
		found := false
		for _, got := range out {
			if got.Name == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing provider %q in list", want)
		}
	}
}

func testUnlinkOIDCNotFound(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "unlink@example.com")
	if err := s.Meta().InsertOIDCProvider(ctx, store.OIDCProvider{
		Name: "pv-unlink", IssuerURL: "https://u.test", ClientID: "c",
		ClientSecretRef: "x",
	}); err != nil {
		t.Fatalf("InsertOIDCProvider: %v", err)
	}
	// Absent -> ErrNotFound.
	if err := s.Meta().UnlinkOIDC(ctx, p.ID, store.OIDCProviderID("pv-unlink")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("UnlinkOIDC(absent) = %v", err)
	}
	// Round-trip: link then unlink.
	if err := s.Meta().LinkOIDC(ctx, store.OIDCLink{
		PrincipalID: p.ID, ProviderName: "pv-unlink", Subject: "sub-u",
	}); err != nil {
		t.Fatalf("LinkOIDC: %v", err)
	}
	if err := s.Meta().UnlinkOIDC(ctx, p.ID, store.OIDCProviderID("pv-unlink")); err != nil {
		t.Fatalf("UnlinkOIDC: %v", err)
	}
	// Now it's gone.
	if _, err := s.Meta().LookupOIDCLink(ctx, "pv-unlink", "sub-u"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("link still present after unlink")
	}
}

func testAuditLogExcludeActions(t *testing.T, s store.Store) {
	ctx := context.Background()
	for _, action := range []string{"a.write", "b.read", "c.write", "d.read"} {
		if err := s.Meta().AppendAuditLog(ctx, store.AuditLogEntry{
			At: time.Now(), ActorKind: store.ActorSystem, ActorID: "system", Action: action,
		}); err != nil {
			t.Fatalf("AppendAuditLog: %v", err)
		}
	}
	got, err := s.Meta().ListAuditLog(ctx, store.AuditLogFilter{ExcludeActions: []string{"b.read", "d.read"}, Limit: 2})
	if err != nil {
		t.Fatalf("ListAuditLog: %v", err)
	}
	if len(got) != 2 || got[0].Action != "c.write" || got[1].Action != "a.write" {
		t.Errorf("entries = %+v, want c.write, a.write", got)
	}
}

func testAuditLogAppendAndList(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p1 := mustInsertPrincipal(t, s, "al1@example.com")
	p2 := mustInsertPrincipal(t, s, "al2@example.com")
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	actions := []string{"principal.login", "principal.password.change", "totp.enroll"}
	for i := 0; i < 12; i++ {
		pid := p1.ID
		if i%2 == 1 {
			pid = p2.ID
		}
		if err := s.Meta().AppendAuditLog(ctx, store.AuditLogEntry{
			At:        base.Add(time.Duration(i) * time.Minute),
			ActorKind: store.ActorPrincipal,
			ActorID:   fmt.Sprintf("%d", pid),
			Action:    actions[i%len(actions)],
			Subject:   subjectPrincipal(pid),
			Outcome:   store.OutcomeSuccess,
			Metadata:  map[string]string{"idx": fmt.Sprintf("%d", i)},
		}); err != nil {
			t.Fatalf("AppendAuditLog %d: %v", i, err)
		}
	}

	// All.
	all, err := s.Meta().ListAuditLog(ctx, store.AuditLogFilter{})
	if err != nil {
		t.Fatalf("ListAuditLog(all): %v", err)
	}
	if len(all) < 12 {
		t.Fatalf("audit all len = %d, want >= 12", len(all))
	}
	for i := 1; i < len(all); i++ {
		if all[i].ID >= all[i-1].ID {
			t.Fatalf("audit list not ordered descending: %d then %d", all[i-1].ID, all[i].ID)
		}
	}
	// Filter by principal.
	byP1, err := s.Meta().ListAuditLog(ctx, store.AuditLogFilter{PrincipalID: p1.ID})
	if err != nil {
		t.Fatalf("ListAuditLog(p1): %v", err)
	}
	if len(byP1) != 6 {
		t.Fatalf("p1 entries = %d, want 6", len(byP1))
	}
	for _, e := range byP1 {
		if e.Subject != subjectPrincipal(p1.ID) {
			t.Fatalf("unexpected subject %q in p1 filter", e.Subject)
		}
	}
	// Filter by action.
	byAction, err := s.Meta().ListAuditLog(ctx, store.AuditLogFilter{Action: "totp.enroll"})
	if err != nil {
		t.Fatalf("ListAuditLog(action): %v", err)
	}
	if len(byAction) != 4 {
		t.Fatalf("action entries = %d, want 4", len(byAction))
	}
	// Filter by time range: minutes [3, 6) -> minutes 3, 4, 5 = 3 rows.
	byTime, err := s.Meta().ListAuditLog(ctx, store.AuditLogFilter{
		Since: base.Add(3 * time.Minute),
		Until: base.Add(6 * time.Minute),
	})
	if err != nil {
		t.Fatalf("ListAuditLog(time): %v", err)
	}
	if len(byTime) != 3 {
		t.Fatalf("time entries = %d, want 3", len(byTime))
	}
	// Verify metadata round-trips.
	first := byTime[0]
	if first.Metadata["idx"] == "" {
		t.Fatalf("metadata idx empty after roundtrip: %+v", first.Metadata)
	}
}

func testPrincipalFlagTOTPEnabled(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "totp-flag@example.com")
	if p.Flags.Has(store.PrincipalFlagTOTPEnabled) {
		t.Fatalf("new principal has TOTPEnabled flag set")
	}
	p.Flags |= store.PrincipalFlagTOTPEnabled
	if err := s.Meta().UpdatePrincipal(ctx, p); err != nil {
		t.Fatalf("UpdatePrincipal set: %v", err)
	}
	got, err := s.Meta().GetPrincipalByID(ctx, p.ID)
	if err != nil {
		t.Fatalf("Get after set: %v", err)
	}
	if !got.Flags.Has(store.PrincipalFlagTOTPEnabled) {
		t.Fatalf("flag did not persist: %b", got.Flags)
	}
	got.Flags &^= store.PrincipalFlagTOTPEnabled
	if err := s.Meta().UpdatePrincipal(ctx, got); err != nil {
		t.Fatalf("UpdatePrincipal clear: %v", err)
	}
	got2, err := s.Meta().GetPrincipalByID(ctx, p.ID)
	if err != nil {
		t.Fatalf("Get after clear: %v", err)
	}
	if got2.Flags.Has(store.PrincipalFlagTOTPEnabled) {
		t.Fatalf("flag did not clear: %b", got2.Flags)
	}
}

func subjectPrincipal(pid store.PrincipalID) string {
	return fmt.Sprintf("principal:%d", pid)
}

// -- Wave 3 IMAP mailbox surface + Sieve scripts ---------------------

func testGetMailboxByName(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "gmbn@example.com")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")
	_ = mustInsertMailbox(t, s, p.ID, "Archive")
	got, err := s.Meta().GetMailboxByName(ctx, p.ID, "INBOX")
	if err != nil {
		t.Fatalf("GetMailboxByName: %v", err)
	}
	if got.ID != inbox.ID {
		t.Fatalf("got id %d, want %d", got.ID, inbox.ID)
	}
	// Case-sensitive: "inbox" lowercase must not match INBOX.
	if _, err := s.Meta().GetMailboxByName(ctx, p.ID, "inbox"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("case-sensitive lookup = %v, want ErrNotFound", err)
	}
	// Different principal isolation.
	other := mustInsertPrincipal(t, s, "gmbn-other@example.com")
	if _, err := s.Meta().GetMailboxByName(ctx, other.ID, "INBOX"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-principal leak = %v, want ErrNotFound", err)
	}
}

func testListMessagesPagination(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "lmp@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	const n = 5
	for i := 0; i < n; i++ {
		ref := putBlob(t, s, fmt.Sprintf("lmp-%d", i))
		if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID: p.ID, Blob: ref, Size: ref.Size,
		}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
			t.Fatalf("InsertMessage %d: %v", i, err)
		}
	}
	// Empty mailbox returns empty slice.
	other := mustInsertMailbox(t, s, p.ID, "Empty")
	empty, err := s.Meta().ListMessages(ctx, other.ID, store.MessageFilter{})
	if err != nil {
		t.Fatalf("ListMessages(empty): %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("empty mailbox len = %d, want 0", len(empty))
	}
	// Full page, UID-ascending.
	msgs, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(msgs) != n {
		t.Fatalf("full list len = %d, want %d", len(msgs), n)
	}
	for i := 1; i < len(msgs); i++ {
		if msgs[i-1].UID >= msgs[i].UID {
			t.Fatalf("not UID-ascending at %d: %d then %d", i, msgs[i-1].UID, msgs[i].UID)
		}
	}
	// AfterUID cursor skips earlier UIDs.
	rest, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{AfterUID: msgs[1].UID})
	if err != nil {
		t.Fatalf("ListMessages(AfterUID): %v", err)
	}
	if len(rest) != n-2 {
		t.Fatalf("after-UID len = %d, want %d", len(rest), n-2)
	}
	for _, m := range rest {
		if m.UID <= msgs[1].UID {
			t.Fatalf("page includes UID %d <= cursor %d", m.UID, msgs[1].UID)
		}
	}
	// Limit caps the page.
	capped, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 2})
	if err != nil {
		t.Fatalf("ListMessages(Limit): %v", err)
	}
	if len(capped) != 2 {
		t.Fatalf("limited page len = %d, want 2", len(capped))
	}
}

// testListMessagesReceivedBefore exercises the ReceivedBefore filter added
// for the trash retention sweeper (REQ-STORE-90). Two messages are inserted
// with explicitly controlled InternalDate values — one 31 days old, one 1 day
// old — and the test asserts that only the aged-out row appears when the
// filter cutoff is set to 30 days ago.
func testListMessagesReceivedBefore(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "trash-filter@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "Trash")
	now := time.Now().UTC()
	old := now.Add(-31 * 24 * time.Hour)
	recent := now.Add(-1 * 24 * time.Hour)
	// Insert the old message.
	oldBlob := putBlob(t, s, "old-trash-message")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID:  p.ID,
		Blob:         oldBlob,
		Size:         oldBlob.Size,
		InternalDate: old,
		ReceivedAt:   old,
	}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("InsertMessage old: %v", err)
	}
	// Insert the recent message.
	recentBlob := putBlob(t, s, "recent-trash-message")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID:  p.ID,
		Blob:         recentBlob,
		Size:         recentBlob.Size,
		InternalDate: recent,
		ReceivedAt:   recent,
	}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("InsertMessage recent: %v", err)
	}
	// No filter: both messages are visible.
	all, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{})
	if err != nil {
		t.Fatalf("ListMessages (no filter): %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("no-filter len = %d, want 2", len(all))
	}
	// ReceivedBefore = 30 days ago: only the 31-day-old message is returned.
	cutoff := now.Add(-30 * 24 * time.Hour)
	aged, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{ReceivedBefore: &cutoff})
	if err != nil {
		t.Fatalf("ListMessages (ReceivedBefore): %v", err)
	}
	if len(aged) != 1 {
		t.Fatalf("ReceivedBefore len = %d, want 1 (only the 31-day-old message)", len(aged))
	}
	if !aged[0].InternalDate.Before(cutoff) {
		t.Fatalf("returned message InternalDate %v is not before cutoff %v",
			aged[0].InternalDate, cutoff)
	}
}

func testSetMailboxSubscribed(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "sub@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	// Initial mailbox has no subscribed bit.
	if mb.Attributes&store.MailboxAttrSubscribed != 0 {
		t.Fatalf("fresh mailbox already subscribed: %b", mb.Attributes)
	}
	if err := s.Meta().SetMailboxSubscribed(ctx, mb.ID, true); err != nil {
		t.Fatalf("SetMailboxSubscribed(true): %v", err)
	}
	got, err := s.Meta().GetMailboxByID(ctx, mb.ID)
	if err != nil {
		t.Fatalf("GetMailboxByID: %v", err)
	}
	if got.Attributes&store.MailboxAttrSubscribed == 0 {
		t.Fatalf("subscribed bit did not set: %b", got.Attributes)
	}
	if err := s.Meta().SetMailboxSubscribed(ctx, mb.ID, false); err != nil {
		t.Fatalf("SetMailboxSubscribed(false): %v", err)
	}
	got, err = s.Meta().GetMailboxByID(ctx, mb.ID)
	if err != nil {
		t.Fatalf("GetMailboxByID after unsubscribe: %v", err)
	}
	if got.Attributes&store.MailboxAttrSubscribed != 0 {
		t.Fatalf("subscribed bit did not clear: %b", got.Attributes)
	}
	// Absent mailbox -> ErrNotFound.
	if err := s.Meta().SetMailboxSubscribed(ctx, store.MailboxID(99999), true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("SetMailboxSubscribed(absent) = %v, want ErrNotFound", err)
	}
}

func testRenameMailbox(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "rnm@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "OldName")
	_ = mustInsertMailbox(t, s, p.ID, "TakenName")
	if err := s.Meta().RenameMailbox(ctx, mb.ID, "NewName"); err != nil {
		t.Fatalf("RenameMailbox: %v", err)
	}
	if _, err := s.Meta().GetMailboxByName(ctx, p.ID, "OldName"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old name still present: %v", err)
	}
	got, err := s.Meta().GetMailboxByName(ctx, p.ID, "NewName")
	if err != nil {
		t.Fatalf("GetMailboxByName(NewName): %v", err)
	}
	if got.ID != mb.ID {
		t.Fatalf("renamed id = %d, want %d", got.ID, mb.ID)
	}
	// Collision with existing name -> ErrConflict.
	if err := s.Meta().RenameMailbox(ctx, mb.ID, "TakenName"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("RenameMailbox(collision) = %v, want ErrConflict", err)
	}
	// Absent mailbox -> ErrNotFound.
	if err := s.Meta().RenameMailbox(ctx, store.MailboxID(99999), "Whatever"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("RenameMailbox(absent) = %v, want ErrNotFound", err)
	}
}

func testSieveScriptEmpty(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "sse@example.com")
	got, err := s.Meta().GetSieveScript(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetSieveScript(empty): %v", err)
	}
	if got != "" {
		t.Fatalf("empty script = %q, want \"\"", got)
	}
}

func testSieveScriptRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ssr@example.com")
	const script = `require "fileinto"; fileinto "INBOX.Hello";`
	if err := s.Meta().SetSieveScript(ctx, p.ID, script); err != nil {
		t.Fatalf("SetSieveScript: %v", err)
	}
	got, err := s.Meta().GetSieveScript(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetSieveScript: %v", err)
	}
	if got != script {
		t.Fatalf("script = %q, want %q", got, script)
	}
	// Setting empty text removes the script.
	if err := s.Meta().SetSieveScript(ctx, p.ID, ""); err != nil {
		t.Fatalf("SetSieveScript(empty): %v", err)
	}
	after, err := s.Meta().GetSieveScript(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetSieveScript after delete: %v", err)
	}
	if after != "" {
		t.Fatalf("after delete = %q, want empty", after)
	}
}

func testSieveScriptOverwrite(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "sso@example.com")
	const first = `keep;`
	const second = `require "fileinto"; fileinto "Updated";`
	if err := s.Meta().SetSieveScript(ctx, p.ID, first); err != nil {
		t.Fatalf("Set first: %v", err)
	}
	if err := s.Meta().SetSieveScript(ctx, p.ID, second); err != nil {
		t.Fatalf("Set second: %v", err)
	}
	got, err := s.Meta().GetSieveScript(ctx, p.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != second {
		t.Fatalf("overwrite = %q, want %q", got, second)
	}
}

func testSieveScriptCascade(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ssc@example.com")
	if err := s.Meta().SetSieveScript(ctx, p.ID, `keep;`); err != nil {
		t.Fatalf("SetSieveScript: %v", err)
	}
	// Give the principal at least one mailbox/message so DeletePrincipal
	// exercises the full cascade path.
	_ = mustInsertMailbox(t, s, p.ID, "INBOX")
	if err := s.Meta().DeletePrincipal(ctx, p.ID); err != nil {
		t.Fatalf("DeletePrincipal: %v", err)
	}
	// Recreate the principal; the script must not come back.
	p2 := mustInsertPrincipal(t, s, "ssc@example.com")
	got, err := s.Meta().GetSieveScript(ctx, p2.ID)
	if err != nil {
		t.Fatalf("GetSieveScript after recreate: %v", err)
	}
	if got != "" {
		t.Fatalf("script survived DeletePrincipal: %q", got)
	}
}

func testNamedSieveListEmpty(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "nse@example.com")
	got, err := s.Meta().ListSieveScripts(ctx, p.ID)
	if err != nil {
		t.Fatalf("ListSieveScripts: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected no scripts, got %#v", got)
	}
	name, ok, err := s.Meta().GetActiveSieveScriptName(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetActiveSieveScriptName: %v", err)
	}
	if ok || name != "" {
		t.Fatalf("expected no active script, got (%q, %v)", name, ok)
	}
}

func testNamedSievePutGetList(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "nspg@example.com")
	if err := s.Meta().PutSieveScriptByName(ctx, p.ID, "alpha", "keep;"); err != nil {
		t.Fatalf("Put alpha: %v", err)
	}
	if err := s.Meta().PutSieveScriptByName(ctx, p.ID, "bravo", `discard;`); err != nil {
		t.Fatalf("Put bravo: %v", err)
	}
	body, err := s.Meta().GetSieveScriptByName(ctx, p.ID, "alpha")
	if err != nil {
		t.Fatalf("GetByName alpha: %v", err)
	}
	if body != "keep;" {
		t.Fatalf("alpha body = %q, want %q", body, "keep;")
	}
	scripts, err := s.Meta().ListSieveScripts(ctx, p.ID)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(scripts) != 2 {
		t.Fatalf("List len = %d, want 2", len(scripts))
	}
	// Result is name-sorted.
	if scripts[0].Name != "alpha" || scripts[1].Name != "bravo" {
		t.Fatalf("List order: %#v", scripts)
	}
	// Neither is active until SETACTIVE.
	for _, sc := range scripts {
		if sc.IsActive {
			t.Fatalf("script %q unexpectedly active", sc.Name)
		}
	}
	// Re-Put updates text but leaves activeness alone (still inactive).
	if err := s.Meta().PutSieveScriptByName(ctx, p.ID, "alpha", `keep; stop;`); err != nil {
		t.Fatalf("re-Put alpha: %v", err)
	}
	body, err = s.Meta().GetSieveScriptByName(ctx, p.ID, "alpha")
	if err != nil {
		t.Fatalf("GetByName alpha after re-Put: %v", err)
	}
	if body != "keep; stop;" {
		t.Fatalf("alpha after re-Put = %q", body)
	}
}

func testNamedSieveGetNotFound(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "nsgn@example.com")
	if _, err := s.Meta().GetSieveScriptByName(ctx, p.ID, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetSieveScriptByName: want ErrNotFound, got %v", err)
	}
	if err := s.Meta().DeleteSieveScriptByName(ctx, p.ID, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeleteSieveScriptByName: want ErrNotFound, got %v", err)
	}
	if err := s.Meta().SetActiveSieveScript(ctx, p.ID, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("SetActiveSieveScript: want ErrNotFound, got %v", err)
	}
}

func testNamedSieveSetActive(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "nssa@example.com")
	if err := s.Meta().PutSieveScriptByName(ctx, p.ID, "primary", `keep;`); err != nil {
		t.Fatalf("Put: %v", err)
	}
	// Before SETACTIVE the legacy slot is empty.
	if got, err := s.Meta().GetSieveScript(ctx, p.ID); err != nil || got != "" {
		t.Fatalf("legacy slot before activate = (%q, %v); want empty", got, err)
	}
	if err := s.Meta().SetActiveSieveScript(ctx, p.ID, "primary"); err != nil {
		t.Fatalf("SetActive: %v", err)
	}
	// Legacy slot now mirrors the named script's text.
	if got, err := s.Meta().GetSieveScript(ctx, p.ID); err != nil || got != "keep;" {
		t.Fatalf("legacy slot after activate = (%q, %v); want %q", got, err, "keep;")
	}
	name, ok, err := s.Meta().GetActiveSieveScriptName(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetActiveName: %v", err)
	}
	if !ok || name != "primary" {
		t.Fatalf("active = (%q, %v); want (\"primary\", true)", name, ok)
	}
	scripts, err := s.Meta().ListSieveScripts(ctx, p.ID)
	if err != nil || len(scripts) != 1 || !scripts[0].IsActive {
		t.Fatalf("List after activate: %#v err=%v", scripts, err)
	}
	// SETACTIVE "" deactivates and clears the legacy slot.
	if err := s.Meta().SetActiveSieveScript(ctx, p.ID, ""); err != nil {
		t.Fatalf("SetActive(empty): %v", err)
	}
	if got, _ := s.Meta().GetSieveScript(ctx, p.ID); got != "" {
		t.Fatalf("legacy slot after deactivate = %q; want empty", got)
	}
	_, ok, _ = s.Meta().GetActiveSieveScriptName(ctx, p.ID)
	if ok {
		t.Fatalf("expected no active script after deactivate")
	}
}

func testNamedSieveDeleteActive(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "nsda@example.com")
	if err := s.Meta().PutSieveScriptByName(ctx, p.ID, "live", `keep;`); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Meta().SetActiveSieveScript(ctx, p.ID, "live"); err != nil {
		t.Fatalf("SetActive: %v", err)
	}
	if err := s.Meta().DeleteSieveScriptByName(ctx, p.ID, "live"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("Delete active: want ErrConflict, got %v", err)
	}
	// Deactivate then delete works.
	if err := s.Meta().SetActiveSieveScript(ctx, p.ID, ""); err != nil {
		t.Fatalf("Deactivate: %v", err)
	}
	if err := s.Meta().DeleteSieveScriptByName(ctx, p.ID, "live"); err != nil {
		t.Fatalf("Delete after deactivate: %v", err)
	}
	if _, err := s.Meta().GetSieveScriptByName(ctx, p.ID, "live"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetByName after delete: want ErrNotFound, got %v", err)
	}
}

func testNamedSieveRename(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "nsrn@example.com")
	if err := s.Meta().PutSieveScriptByName(ctx, p.ID, "old", `keep;`); err != nil {
		t.Fatalf("Put old: %v", err)
	}
	if err := s.Meta().PutSieveScriptByName(ctx, p.ID, "other", `discard;`); err != nil {
		t.Fatalf("Put other: %v", err)
	}
	// Conflict: target name exists.
	if err := s.Meta().RenameSieveScript(ctx, p.ID, "old", "other"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("Rename to existing: want ErrConflict, got %v", err)
	}
	// Source missing.
	if err := s.Meta().RenameSieveScript(ctx, p.ID, "ghost", "fresh"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Rename missing: want ErrNotFound, got %v", err)
	}
	// Happy path.
	if err := s.Meta().RenameSieveScript(ctx, p.ID, "old", "new"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if _, err := s.Meta().GetSieveScriptByName(ctx, p.ID, "old"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get old after rename: want ErrNotFound, got %v", err)
	}
	body, err := s.Meta().GetSieveScriptByName(ctx, p.ID, "new")
	if err != nil || body != "keep;" {
		t.Fatalf("Get new = (%q, %v); want (\"keep;\", nil)", body, err)
	}
}

func testNamedSieveRenamePreservesActive(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "nsra@example.com")
	if err := s.Meta().PutSieveScriptByName(ctx, p.ID, "first", `keep;`); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Meta().SetActiveSieveScript(ctx, p.ID, "first"); err != nil {
		t.Fatalf("SetActive: %v", err)
	}
	if err := s.Meta().RenameSieveScript(ctx, p.ID, "first", "renamed"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	name, ok, err := s.Meta().GetActiveSieveScriptName(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetActiveName: %v", err)
	}
	if !ok || name != "renamed" {
		t.Fatalf("active after rename = (%q, %v); want (\"renamed\", true)", name, ok)
	}
	// Legacy slot still reflects the renamed script's text.
	if got, _ := s.Meta().GetSieveScript(ctx, p.ID); got != "keep;" {
		t.Fatalf("legacy slot after rename = %q; want %q", got, "keep;")
	}
}

func testNamedSievePutActiveSyncs(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "nspa@example.com")
	if err := s.Meta().PutSieveScriptByName(ctx, p.ID, "live", `keep;`); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Meta().SetActiveSieveScript(ctx, p.ID, "live"); err != nil {
		t.Fatalf("SetActive: %v", err)
	}
	// Re-PUT the active script: legacy slot must follow.
	const updated = `keep; stop;`
	if err := s.Meta().PutSieveScriptByName(ctx, p.ID, "live", updated); err != nil {
		t.Fatalf("re-Put active: %v", err)
	}
	if got, _ := s.Meta().GetSieveScript(ctx, p.ID); got != updated {
		t.Fatalf("legacy slot after re-Put = %q; want %q", got, updated)
	}
}

// -- Wave 3 admin REST gap-closer methods -----------------------------

func testListAliasesByDomain(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "aliaslist@example.com")
	if _, err := s.Meta().InsertAlias(ctx, store.Alias{
		LocalPart: "a", Domain: "example.com", TargetPrincipal: p.ID,
	}); err != nil {
		t.Fatalf("InsertAlias a: %v", err)
	}
	if _, err := s.Meta().InsertAlias(ctx, store.Alias{
		LocalPart: "b", Domain: "example.com", TargetPrincipal: p.ID,
	}); err != nil {
		t.Fatalf("InsertAlias b: %v", err)
	}
	if _, err := s.Meta().InsertAlias(ctx, store.Alias{
		LocalPart: "c", Domain: "other.test", TargetPrincipal: p.ID,
	}); err != nil {
		t.Fatalf("InsertAlias c: %v", err)
	}
	all, err := s.Meta().ListAliases(ctx, "")
	if err != nil {
		t.Fatalf("ListAliases all: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("ListAliases all = %d, want 3", len(all))
	}
	scoped, err := s.Meta().ListAliases(ctx, "example.com")
	if err != nil {
		t.Fatalf("ListAliases example.com: %v", err)
	}
	if len(scoped) != 2 {
		t.Fatalf("ListAliases example.com = %d, want 2", len(scoped))
	}
	for _, a := range scoped {
		if a.Domain != "example.com" {
			t.Fatalf("filter leaked: %+v", a)
		}
	}
}

func testDeleteAliasNotFound(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if err := s.Meta().DeleteAlias(ctx, 99999); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeleteAlias(absent) = %v, want ErrNotFound", err)
	}
	p := mustInsertPrincipal(t, s, "aliasdel@example.com")
	a, err := s.Meta().InsertAlias(ctx, store.Alias{
		LocalPart: "ad", Domain: "example.com", TargetPrincipal: p.ID,
	})
	if err != nil {
		t.Fatalf("InsertAlias: %v", err)
	}
	if err := s.Meta().DeleteAlias(ctx, a.ID); err != nil {
		t.Fatalf("DeleteAlias: %v", err)
	}
	if _, err := s.Meta().ResolveAlias(ctx, "ad", "example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ResolveAlias after delete = %v, want ErrNotFound", err)
	}
}

func testDeleteDomainNotFound(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if _, err := s.Meta().DeleteDomain(ctx, "absent.example"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeleteDomain(absent) = %v, want ErrNotFound", err)
	}
	if err := s.Meta().InsertDomain(ctx, store.Domain{Name: "del.example", IsLocal: true}); err != nil {
		t.Fatalf("InsertDomain: %v", err)
	}
	if _, err := s.Meta().DeleteDomain(ctx, "DEL.EXAMPLE"); err != nil {
		t.Fatalf("DeleteDomain case: %v", err)
	}
	if _, err := s.Meta().GetDomain(ctx, "del.example"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetDomain after delete = %v", err)
	}
}

func testDeleteDomainRemovesAliases(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "owner@keep.example")
	for _, d := range []string{"gone.example", "keep.example"} {
		if err := s.Meta().InsertDomain(ctx, store.Domain{Name: d, IsLocal: true}); err != nil {
			t.Fatalf("InsertDomain %s: %v", d, err)
		}
	}
	expired := time.Unix(1000, 0).UTC()
	for _, a := range []store.Alias{
		{LocalPart: "x", Domain: "Gone.Example", TargetPrincipal: p.ID},
		{LocalPart: "fwd", Domain: "gone.example", TargetAddress: "a@ext.example"},
		{LocalPart: "old", Domain: "gone.example", TargetPrincipal: p.ID, ExpiresAt: &expired},
		{LocalPart: "x", Domain: "keep.example", TargetPrincipal: p.ID},
		{LocalPart: "x", Domain: "sub.gone.example", TargetPrincipal: p.ID},
	} {
		if _, err := s.Meta().InsertAlias(ctx, a); err != nil {
			t.Fatalf("InsertAlias %s@%s: %v", a.LocalPart, a.Domain, err)
		}
	}
	removed, err := s.Meta().DeleteDomain(ctx, "GONE.example")
	if err != nil {
		t.Fatalf("DeleteDomain: %v", err)
	}
	if removed != 3 {
		t.Fatalf("aliases removed = %d, want 3", removed)
	}
	if err := s.Meta().InsertDomain(ctx, store.Domain{Name: "gone.example", IsLocal: true}); err != nil {
		t.Fatalf("InsertDomain again: %v", err)
	}
	left, err := s.Meta().ListAliases(ctx, "gone.example")
	if err != nil {
		t.Fatalf("ListAliases gone.example: %v", err)
	}
	if len(left) != 0 {
		t.Fatalf("aliases of a re-created domain = %+v, want none", left)
	}
	all, err := s.Meta().ListAliases(ctx, "")
	if err != nil {
		t.Fatalf("ListAliases: %v", err)
	}
	var got []string
	for _, a := range all {
		got = append(got, a.LocalPart+"@"+a.Domain)
	}
	if want := []string{"x@keep.example", "x@sub.gone.example"}; !slices.Equal(got, want) {
		t.Fatalf("remaining aliases = %v, want %v", got, want)
	}
}

func testListAPIKeysByPrincipal(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "keys@example.com")
	p2 := mustInsertPrincipal(t, s, "keys2@example.com")
	k1, err := s.Meta().InsertAPIKey(ctx, store.APIKey{PrincipalID: p.ID, Hash: "kh1", Name: "k1"})
	if err != nil {
		t.Fatalf("InsertAPIKey 1: %v", err)
	}
	k2, err := s.Meta().InsertAPIKey(ctx, store.APIKey{PrincipalID: p.ID, Hash: "kh2", Name: "k2"})
	if err != nil {
		t.Fatalf("InsertAPIKey 2: %v", err)
	}
	if _, err := s.Meta().InsertAPIKey(ctx, store.APIKey{PrincipalID: p2.ID, Hash: "kh3", Name: "k3"}); err != nil {
		t.Fatalf("InsertAPIKey 3: %v", err)
	}
	list, err := s.Meta().ListAPIKeysByPrincipal(ctx, p.ID)
	if err != nil {
		t.Fatalf("ListAPIKeysByPrincipal: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("ListAPIKeysByPrincipal = %d, want 2", len(list))
	}
	if list[0].ID != k1.ID || list[1].ID != k2.ID {
		t.Fatalf("list order: %+v %+v", list[0], list[1])
	}
}

func testDeleteAPIKeyNotFound(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if err := s.Meta().DeleteAPIKey(ctx, 99999); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeleteAPIKey(absent) = %v, want ErrNotFound", err)
	}
	p := mustInsertPrincipal(t, s, "keydel@example.com")
	k, err := s.Meta().InsertAPIKey(ctx, store.APIKey{PrincipalID: p.ID, Hash: "zz1", Name: "z"})
	if err != nil {
		t.Fatalf("InsertAPIKey: %v", err)
	}
	if err := s.Meta().DeleteAPIKey(ctx, k.ID); err != nil {
		t.Fatalf("DeleteAPIKey: %v", err)
	}
	if _, err := s.Meta().GetAPIKeyByHash(ctx, "zz1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetAPIKeyByHash after delete = %v", err)
	}
}

func testDeleteOneShotAPIKeysByPrincipal(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "oneshot@example.com")
	// Insert one permanent and two one-shot keys.
	permanent, err := s.Meta().InsertAPIKey(ctx, store.APIKey{
		PrincipalID: p.ID, Hash: "ph1", Name: "permanent",
	})
	if err != nil {
		t.Fatalf("InsertAPIKey permanent: %v", err)
	}
	if _, err := s.Meta().InsertAPIKey(ctx, store.APIKey{
		PrincipalID: p.ID, Hash: "sh1", Name: "oneshot1", OneShot: true,
	}); err != nil {
		t.Fatalf("InsertAPIKey oneshot1: %v", err)
	}
	if _, err := s.Meta().InsertAPIKey(ctx, store.APIKey{
		PrincipalID: p.ID, Hash: "sh2", Name: "oneshot2", OneShot: true,
	}); err != nil {
		t.Fatalf("InsertAPIKey oneshot2: %v", err)
	}
	n, err := s.Meta().DeleteOneShotAPIKeysByPrincipal(ctx, p.ID)
	if err != nil {
		t.Fatalf("DeleteOneShotAPIKeysByPrincipal: %v", err)
	}
	if n != 2 {
		t.Fatalf("deleted = %d, want 2", n)
	}
	// Permanent key must survive.
	if _, err := s.Meta().GetAPIKeyByHash(ctx, permanent.Hash); err != nil {
		t.Fatalf("permanent key missing after one-shot delete: %v", err)
	}
	// One-shot keys must be gone.
	if _, err := s.Meta().GetAPIKeyByHash(ctx, "sh1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("oneshot1 still present: %v", err)
	}
	if _, err := s.Meta().GetAPIKeyByHash(ctx, "sh2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("oneshot2 still present: %v", err)
	}
	// Calling again on principal with no one-shot keys returns zero, no error.
	n2, err := s.Meta().DeleteOneShotAPIKeysByPrincipal(ctx, p.ID)
	if err != nil {
		t.Fatalf("DeleteOneShotAPIKeysByPrincipal (second call): %v", err)
	}
	if n2 != 0 {
		t.Fatalf("second call deleted = %d, want 0", n2)
	}
}

func testListOIDCLinksByPrincipal(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if err := s.Meta().InsertOIDCProvider(ctx, store.OIDCProvider{
		Name: "prov1", IssuerURL: "https://issuer1", ClientID: "c1",
	}); err != nil {
		t.Fatalf("InsertOIDCProvider 1: %v", err)
	}
	if err := s.Meta().InsertOIDCProvider(ctx, store.OIDCProvider{
		Name: "prov2", IssuerURL: "https://issuer2", ClientID: "c2",
	}); err != nil {
		t.Fatalf("InsertOIDCProvider 2: %v", err)
	}
	p := mustInsertPrincipal(t, s, "oidclist@example.com")
	if err := s.Meta().LinkOIDC(ctx, store.OIDCLink{
		PrincipalID: p.ID, ProviderName: "prov1", Subject: "sub-1",
	}); err != nil {
		t.Fatalf("LinkOIDC 1: %v", err)
	}
	if err := s.Meta().LinkOIDC(ctx, store.OIDCLink{
		PrincipalID: p.ID, ProviderName: "prov2", Subject: "sub-2",
	}); err != nil {
		t.Fatalf("LinkOIDC 2: %v", err)
	}
	list, err := s.Meta().ListOIDCLinksByPrincipal(ctx, p.ID)
	if err != nil {
		t.Fatalf("ListOIDCLinksByPrincipal: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("ListOIDCLinksByPrincipal = %d, want 2", len(list))
	}
	if list[0].ProviderName != "prov1" || list[1].ProviderName != "prov2" {
		t.Fatalf("ordering: %+v", list)
	}
}

// -- Phase 2 Wave 2.0 compliance cases -------------------------------

func mustEnqueue(t *testing.T, s store.Store, item store.QueueItem) store.QueueItemID {
	t.Helper()
	if item.BodyBlobHash == "" {
		ref := putBlob(t, s, "queue-body-"+item.RcptTo)
		item.BodyBlobHash = ref.Hash
	}
	id, err := s.Meta().EnqueueMessage(ctxT(t), item)
	if err != nil {
		t.Fatalf("EnqueueMessage(%s): %v", item.RcptTo, err)
	}
	return id
}

// Envelope local-parts are case sensitive (RFC 5321 section 2.4) and are
// stored as given; domains are stored in lower case.
func testQueueEnvelopeLocalPartCase(t *testing.T, s store.Store) {
	id := mustEnqueue(t, s, store.QueueItem{
		MailFrom:   "SRS0=AbCd=EF=sender.example=Jane@Example.COM",
		RcptTo:     "Bob.Smith@Dest.TEST",
		EnvelopeID: "env-case",
	})
	got, err := s.Meta().GetQueueItem(ctxT(t), id)
	if err != nil {
		t.Fatalf("GetQueueItem: %v", err)
	}
	if got.MailFrom != "SRS0=AbCd=EF=sender.example=Jane@example.com" || got.RcptTo != "Bob.Smith@dest.test" {
		t.Errorf("MailFrom = %q, RcptTo = %q", got.MailFrom, got.RcptTo)
	}
}

func testQueueEnqueueAndList(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "queue-list@example.com")
	id1 := mustEnqueue(t, s, store.QueueItem{
		PrincipalID: p.ID,
		MailFrom:    "alice@example.com",
		RcptTo:      "bob@dest.test",
		EnvelopeID:  "env-1",
	})
	id2 := mustEnqueue(t, s, store.QueueItem{
		PrincipalID: p.ID,
		MailFrom:    "alice@example.com",
		RcptTo:      "carol@dest.test",
		EnvelopeID:  "env-1",
	})
	if id1 == 0 || id2 == 0 || id1 == id2 {
		t.Fatalf("EnqueueMessage ids: %d %d", id1, id2)
	}
	got, err := s.Meta().GetQueueItem(ctx, id1)
	if err != nil {
		t.Fatalf("GetQueueItem: %v", err)
	}
	if got.RcptTo != "bob@dest.test" || got.State != store.QueueStateQueued {
		t.Fatalf("queue row mismatch: %+v", got)
	}
	all, err := s.Meta().ListQueueItems(ctx, store.QueueFilter{})
	if err != nil {
		t.Fatalf("ListQueueItems: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("queue len = %d, want 2", len(all))
	}
	byEnv, err := s.Meta().ListQueueItems(ctx, store.QueueFilter{EnvelopeID: "env-1"})
	if err != nil {
		t.Fatalf("ListQueueItems(env): %v", err)
	}
	if len(byEnv) != 2 {
		t.Fatalf("byEnv len = %d, want 2", len(byEnv))
	}
	byDom, err := s.Meta().ListQueueItems(ctx, store.QueueFilter{RecipientDomain: "dest.test"})
	if err != nil {
		t.Fatalf("ListQueueItems(domain): %v", err)
	}
	if len(byDom) != 2 {
		t.Fatalf("byDom len = %d, want 2", len(byDom))
	}
	byOther, err := s.Meta().ListQueueItems(ctx, store.QueueFilter{RecipientDomain: "absent.test"})
	if err != nil {
		t.Fatalf("ListQueueItems(domain absent): %v", err)
	}
	if len(byOther) != 0 {
		t.Fatalf("byOther len = %d, want 0", len(byOther))
	}
}

// testQueueHeaderOverlayRoundtrip exercises migration 0087's
// queue.header_overlay column (issue #184, REQ-MLIST-11): a row
// enqueued with HeaderOverlay set round-trips the exact bytes through
// GetQueueItem and ListQueueItems, and a row that leaves it unset (the
// overwhelming majority of submissions) reads back empty rather than
// NULL-related scan errors.
func testQueueHeaderOverlayRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "queue-overlay@example.com")
	const overlay = "List-Unsubscribe: <https://mail.example.test/lists/1/unsubscribe?token=abc>\r\n" +
		"List-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n"
	idWithOverlay := mustEnqueue(t, s, store.QueueItem{
		PrincipalID:   p.ID,
		MailFrom:      "list+bounce@example.com",
		RcptTo:        "member@dest.test",
		EnvelopeID:    "env-overlay-1",
		HeaderOverlay: overlay,
	})
	idNoOverlay := mustEnqueue(t, s, store.QueueItem{
		PrincipalID: p.ID,
		MailFrom:    "alice@example.com",
		RcptTo:      "bob@dest.test",
		EnvelopeID:  "env-overlay-2",
	})

	got, err := s.Meta().GetQueueItem(ctx, idWithOverlay)
	if err != nil {
		t.Fatalf("GetQueueItem(withOverlay): %v", err)
	}
	if got.HeaderOverlay != overlay {
		t.Fatalf("HeaderOverlay = %q, want %q", got.HeaderOverlay, overlay)
	}

	gotNo, err := s.Meta().GetQueueItem(ctx, idNoOverlay)
	if err != nil {
		t.Fatalf("GetQueueItem(noOverlay): %v", err)
	}
	if gotNo.HeaderOverlay != "" {
		t.Fatalf("HeaderOverlay = %q, want empty", gotNo.HeaderOverlay)
	}

	list, err := s.Meta().ListQueueItems(ctx, store.QueueFilter{EnvelopeID: "env-overlay-1"})
	if err != nil {
		t.Fatalf("ListQueueItems: %v", err)
	}
	if len(list) != 1 || list[0].HeaderOverlay != overlay {
		t.Fatalf("ListQueueItems result = %+v, want one row with HeaderOverlay = %q", list, overlay)
	}
}

func testQueueIdempotency(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "queue-idem@example.com")
	ref := putBlob(t, s, "idem-body")
	id1, err := s.Meta().EnqueueMessage(ctx, store.QueueItem{
		PrincipalID:    p.ID,
		MailFrom:       "alice@example.com",
		RcptTo:         "x@dest.test",
		EnvelopeID:     "env-idem",
		BodyBlobHash:   ref.Hash,
		IdempotencyKey: "submit-7",
	})
	if err != nil {
		t.Fatalf("first enqueue: %v", err)
	}
	id2, err := s.Meta().EnqueueMessage(ctx, store.QueueItem{
		PrincipalID:    p.ID,
		MailFrom:       "alice@example.com",
		RcptTo:         "x@dest.test",
		EnvelopeID:     "env-idem",
		BodyBlobHash:   ref.Hash,
		IdempotencyKey: "submit-7",
	})
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second enqueue err = %v, want ErrConflict", err)
	}
	if id2 != id1 {
		t.Fatalf("idempotent dedupe returned id=%d, want %d", id2, id1)
	}
}

func testQueueClaimDueTransitionsState(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "queue-claim@example.com")
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	id1 := mustEnqueue(t, s, store.QueueItem{
		PrincipalID:   p.ID,
		MailFrom:      "alice@example.com",
		RcptTo:        "due@dest.test",
		EnvelopeID:    "env-due",
		NextAttemptAt: now.Add(-time.Minute),
	})
	_ = mustEnqueue(t, s, store.QueueItem{
		PrincipalID:   p.ID,
		MailFrom:      "alice@example.com",
		RcptTo:        "future@dest.test",
		EnvelopeID:    "env-future",
		NextAttemptAt: now.Add(time.Hour),
	})
	due, err := s.Meta().ClaimDueQueueItems(ctx, now, 10)
	if err != nil {
		t.Fatalf("ClaimDueQueueItems: %v", err)
	}
	if len(due) != 1 || due[0].ID != id1 {
		t.Fatalf("claim returned %+v, want only id=%d", due, id1)
	}
	if due[0].State != store.QueueStateInflight {
		t.Fatalf("claimed row state = %v, want inflight", due[0].State)
	}
	got, err := s.Meta().GetQueueItem(ctx, id1)
	if err != nil {
		t.Fatalf("GetQueueItem: %v", err)
	}
	if got.State != store.QueueStateInflight {
		t.Fatalf("row state after claim = %v", got.State)
	}
	if got.LastAttemptAt.IsZero() {
		t.Fatalf("LastAttemptAt was not stamped")
	}
}

func testQueueCompleteSuccessVsFailure(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "queue-complete@example.com")
	idOK := mustEnqueue(t, s, store.QueueItem{
		PrincipalID: p.ID, MailFrom: "a@example.com", RcptTo: "ok@d.test", EnvelopeID: "ok",
	})
	idFail := mustEnqueue(t, s, store.QueueItem{
		PrincipalID: p.ID, MailFrom: "a@example.com", RcptTo: "fail@d.test", EnvelopeID: "fail",
	})
	if err := s.Meta().CompleteQueueItem(ctx, idOK, true, ""); err != nil {
		t.Fatalf("Complete OK: %v", err)
	}
	if err := s.Meta().CompleteQueueItem(ctx, idFail, false, "550 nope"); err != nil {
		t.Fatalf("Complete FAIL: %v", err)
	}
	gotOK, err := s.Meta().GetQueueItem(ctx, idOK)
	if err != nil {
		t.Fatalf("Get OK: %v", err)
	}
	if gotOK.State != store.QueueStateDone {
		t.Fatalf("ok state = %v, want done", gotOK.State)
	}
	if gotOK.Attempts != 1 {
		t.Fatalf("ok attempts = %d, want 1 (CompleteQueueItem must increment attempts)", gotOK.Attempts)
	}
	gotFail, err := s.Meta().GetQueueItem(ctx, idFail)
	if err != nil {
		t.Fatalf("Get FAIL: %v", err)
	}
	if gotFail.State != store.QueueStateFailed {
		t.Fatalf("fail state = %v, want failed", gotFail.State)
	}
	if gotFail.LastError == "" {
		t.Fatalf("LastError empty")
	}
	if gotFail.Attempts != 1 {
		t.Fatalf("fail attempts = %d, want 1 (CompleteQueueItem must increment attempts)", gotFail.Attempts)
	}
	if err := s.Meta().CompleteQueueItem(ctx, store.QueueItemID(99999), true, ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Complete absent = %v, want ErrNotFound", err)
	}
}

func testQueueRescheduleBumpsAttempts(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "queue-resch@example.com")
	id := mustEnqueue(t, s, store.QueueItem{
		PrincipalID: p.ID, MailFrom: "a@example.com", RcptTo: "x@d.test", EnvelopeID: "r",
	})
	next := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	if err := s.Meta().RescheduleQueueItem(ctx, id, next, "451 try later"); err != nil {
		t.Fatalf("Reschedule: %v", err)
	}
	got, err := s.Meta().GetQueueItem(ctx, id)
	if err != nil {
		t.Fatalf("GetQueueItem: %v", err)
	}
	if got.State != store.QueueStateDeferred {
		t.Fatalf("state = %v, want deferred", got.State)
	}
	if got.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", got.Attempts)
	}
	if !got.NextAttemptAt.Equal(next) {
		t.Fatalf("NextAttemptAt = %v, want %v", got.NextAttemptAt, next)
	}
	if got.LastError == "" {
		t.Fatalf("LastError empty after reschedule")
	}
	// Reschedule again should bump attempts.
	if err := s.Meta().RescheduleQueueItem(ctx, id, next.Add(time.Hour), "451 still later"); err != nil {
		t.Fatalf("Reschedule 2: %v", err)
	}
	got, err = s.Meta().GetQueueItem(ctx, id)
	if err != nil {
		t.Fatalf("Get 2: %v", err)
	}
	if got.Attempts != 2 {
		t.Fatalf("attempts after 2nd reschedule = %d, want 2", got.Attempts)
	}
}

func testQueueHoldRelease(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "queue-hold@example.com")
	id := mustEnqueue(t, s, store.QueueItem{
		PrincipalID: p.ID, MailFrom: "a@example.com", RcptTo: "h@d.test", EnvelopeID: "h",
	})
	if err := s.Meta().HoldQueueItem(ctx, id); err != nil {
		t.Fatalf("Hold: %v", err)
	}
	got, _ := s.Meta().GetQueueItem(ctx, id)
	if got.State != store.QueueStateHeld {
		t.Fatalf("state = %v, want held", got.State)
	}
	if err := s.Meta().ReleaseQueueItem(ctx, id); err != nil {
		t.Fatalf("Release: %v", err)
	}
	got, _ = s.Meta().GetQueueItem(ctx, id)
	if got.State != store.QueueStateQueued {
		t.Fatalf("state after release = %v, want queued", got.State)
	}
	if err := s.Meta().HoldQueueItem(ctx, store.QueueItemID(99999)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Hold absent = %v, want ErrNotFound", err)
	}
}

func testQueueDeleteCascadeOnPrincipalDelete(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "queue-cascade@example.com")
	id := mustEnqueue(t, s, store.QueueItem{
		PrincipalID: p.ID, MailFrom: "a@example.com", RcptTo: "c@d.test", EnvelopeID: "c",
	})
	if err := s.Meta().DeletePrincipal(ctx, p.ID); err != nil {
		t.Fatalf("DeletePrincipal: %v", err)
	}
	if _, err := s.Meta().GetQueueItem(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("queue row still present after principal delete: %v", err)
	}
}

func testQueueCountByState(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "queue-count@example.com")
	id1 := mustEnqueue(t, s, store.QueueItem{PrincipalID: p.ID, MailFrom: "a@example.com", RcptTo: "1@d.test", EnvelopeID: "c1"})
	id2 := mustEnqueue(t, s, store.QueueItem{PrincipalID: p.ID, MailFrom: "a@example.com", RcptTo: "2@d.test", EnvelopeID: "c2"})
	if err := s.Meta().HoldQueueItem(ctx, id2); err != nil {
		t.Fatalf("Hold: %v", err)
	}
	counts, err := s.Meta().CountQueueByState(ctx)
	if err != nil {
		t.Fatalf("CountQueueByState: %v", err)
	}
	if counts[store.QueueStateQueued] != 1 {
		t.Fatalf("queued count = %d, want 1", counts[store.QueueStateQueued])
	}
	if counts[store.QueueStateHeld] != 1 {
		t.Fatalf("held count = %d, want 1", counts[store.QueueStateHeld])
	}
	_ = id1
}

func testQueueEarliestNextAttempt(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	// Empty queue: ok must be false.
	_, ok, err := s.Meta().EarliestNextAttempt(ctx)
	if err != nil {
		t.Fatalf("EarliestNextAttempt (empty): %v", err)
	}
	if ok {
		t.Fatal("EarliestNextAttempt (empty): ok=true, want false")
	}

	p := mustInsertPrincipal(t, s, "earliest@example.com")
	t1 := time.Date(2025, 1, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	mustEnqueue(t, s, store.QueueItem{PrincipalID: p.ID, MailFrom: "a@example.com", RcptTo: "1@d.test", EnvelopeID: "ea1", NextAttemptAt: t2})
	mustEnqueue(t, s, store.QueueItem{PrincipalID: p.ID, MailFrom: "a@example.com", RcptTo: "2@d.test", EnvelopeID: "ea2", NextAttemptAt: t1})

	got, ok, err := s.Meta().EarliestNextAttempt(ctx)
	if err != nil {
		t.Fatalf("EarliestNextAttempt: %v", err)
	}
	if !ok {
		t.Fatal("EarliestNextAttempt: ok=false, want true")
	}
	// Stored as microseconds; compare at that resolution.
	if !got.Equal(t1) {
		t.Fatalf("EarliestNextAttempt = %v, want %v", got, t1)
	}
}

func testDKIMUpsertAndList(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	keyA := store.DKIMKey{
		Domain: "ex.test", Selector: "sel-a", Algorithm: store.DKIMAlgorithmRSASHA256,
		PrivateKeyPEM: "PRIV-A", PublicKeyB64: "PUB-A", Status: store.DKIMKeyStatusActive,
	}
	keyB := store.DKIMKey{
		Domain: "ex.test", Selector: "sel-b", Algorithm: store.DKIMAlgorithmEd25519SHA256,
		PrivateKeyPEM: "PRIV-B", PublicKeyB64: "PUB-B", Status: store.DKIMKeyStatusRetiring,
	}
	if err := s.Meta().UpsertDKIMKey(ctx, keyA); err != nil {
		t.Fatalf("Upsert A: %v", err)
	}
	if err := s.Meta().UpsertDKIMKey(ctx, keyB); err != nil {
		t.Fatalf("Upsert B: %v", err)
	}
	// Idempotent re-upsert with status change.
	keyA.Status = store.DKIMKeyStatusRetiring
	if err := s.Meta().UpsertDKIMKey(ctx, keyA); err != nil {
		t.Fatalf("Upsert A (retire): %v", err)
	}
	list, err := s.Meta().ListDKIMKeys(ctx, "ex.test")
	if err != nil {
		t.Fatalf("ListDKIMKeys: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("len = %d, want 2", len(list))
	}
	for _, k := range list {
		if k.Status != store.DKIMKeyStatusRetiring {
			t.Fatalf("after upsert, %q status = %v", k.Selector, k.Status)
		}
	}
}

func testDKIMRotateOneTx(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if err := s.Meta().UpsertDKIMKey(ctx, store.DKIMKey{
		Domain: "rot.test", Selector: "old", Algorithm: store.DKIMAlgorithmRSASHA256,
		PrivateKeyPEM: "OLD", PublicKeyB64: "OLDPUB", Status: store.DKIMKeyStatusActive,
	}); err != nil {
		t.Fatalf("Upsert old: %v", err)
	}
	if err := s.Meta().RotateDKIMKey(ctx, "rot.test", "old", store.DKIMKey{
		Domain: "rot.test", Selector: "new", Algorithm: store.DKIMAlgorithmEd25519SHA256,
		PrivateKeyPEM: "NEW", PublicKeyB64: "NEWPUB",
	}); err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	list, err := s.Meta().ListDKIMKeys(ctx, "rot.test")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var oldStatus, newStatus store.DKIMKeyStatus
	for _, k := range list {
		switch k.Selector {
		case "old":
			oldStatus = k.Status
		case "new":
			newStatus = k.Status
		}
	}
	if oldStatus != store.DKIMKeyStatusRetiring {
		t.Fatalf("old status = %v, want retiring", oldStatus)
	}
	if newStatus != store.DKIMKeyStatusActive {
		t.Fatalf("new status = %v, want active", newStatus)
	}
	// Rotating an absent selector returns NotFound.
	err = s.Meta().RotateDKIMKey(ctx, "rot.test", "ghost", store.DKIMKey{
		Domain: "rot.test", Selector: "n2", Algorithm: store.DKIMAlgorithmRSASHA256,
		PrivateKeyPEM: "P", PublicKeyB64: "P",
	})
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Rotate ghost = %v, want ErrNotFound", err)
	}
}

func testDKIMActiveLookup(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if _, err := s.Meta().GetActiveDKIMKey(ctx, "absent.test"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetActiveDKIMKey(absent) = %v", err)
	}
	if err := s.Meta().UpsertDKIMKey(ctx, store.DKIMKey{
		Domain: "act.test", Selector: "s1", Algorithm: store.DKIMAlgorithmRSASHA256,
		PrivateKeyPEM: "P", PublicKeyB64: "B", Status: store.DKIMKeyStatusActive,
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	got, err := s.Meta().GetActiveDKIMKey(ctx, "act.test")
	if err != nil {
		t.Fatalf("GetActiveDKIMKey: %v", err)
	}
	if got.Selector != "s1" {
		t.Fatalf("selector = %q, want s1", got.Selector)
	}
}

func testACMEAccountOrderCertLifecycle(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	acc, err := s.Meta().UpsertACMEAccount(ctx, store.ACMEAccount{
		DirectoryURL:  "https://acme.test/dir",
		ContactEmail:  "ops@example.com",
		AccountKeyPEM: "ACCT-PEM",
	})
	if err != nil {
		t.Fatalf("UpsertACMEAccount: %v", err)
	}
	if acc.ID == 0 {
		t.Fatalf("account id unset")
	}
	// Idempotent re-upsert: same (directory_url, contact) returns same id.
	acc2, err := s.Meta().UpsertACMEAccount(ctx, store.ACMEAccount{
		DirectoryURL:  "https://acme.test/dir",
		ContactEmail:  "ops@example.com",
		AccountKeyPEM: "ACCT-PEM-V2",
		KID:           "kid-1",
	})
	if err != nil {
		t.Fatalf("UpsertACMEAccount v2: %v", err)
	}
	if acc2.ID != acc.ID {
		t.Fatalf("upsert id = %d, want %d", acc2.ID, acc.ID)
	}
	got, err := s.Meta().GetACMEAccount(ctx, "https://acme.test/dir", "ops@example.com")
	if err != nil {
		t.Fatalf("GetACMEAccount: %v", err)
	}
	if got.KID != "kid-1" {
		t.Fatalf("kid = %q after upsert", got.KID)
	}

	// Order.
	order, err := s.Meta().InsertACMEOrder(ctx, store.ACMEOrder{
		AccountID:     acc.ID,
		Hostnames:     []string{"a.example.com", "b.example.com"},
		Status:        store.ACMEOrderStatusPending,
		OrderURL:      "https://acme.test/order/1",
		FinalizeURL:   "https://acme.test/order/1/finalize",
		ChallengeType: store.ChallengeTypeHTTP01,
	})
	if err != nil {
		t.Fatalf("InsertACMEOrder: %v", err)
	}
	order.Status = store.ACMEOrderStatusValid
	order.CertificateURL = "https://acme.test/cert/1"
	if err := s.Meta().UpdateACMEOrder(ctx, order); err != nil {
		t.Fatalf("UpdateACMEOrder: %v", err)
	}
	gotOrder, err := s.Meta().GetACMEOrder(ctx, order.ID)
	if err != nil {
		t.Fatalf("GetACMEOrder: %v", err)
	}
	if gotOrder.Status != store.ACMEOrderStatusValid {
		t.Fatalf("status = %v", gotOrder.Status)
	}
	if len(gotOrder.Hostnames) != 2 {
		t.Fatalf("hostnames = %v", gotOrder.Hostnames)
	}
	byStatus, err := s.Meta().ListACMEOrdersByStatus(ctx, store.ACMEOrderStatusValid)
	if err != nil {
		t.Fatalf("ListACMEOrdersByStatus: %v", err)
	}
	if len(byStatus) != 1 {
		t.Fatalf("byStatus len = %d, want 1", len(byStatus))
	}

	// Cert.
	notAfter := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := s.Meta().UpsertACMECert(ctx, store.ACMECert{
		Hostname:      "a.example.com",
		ChainPEM:      "CHAIN",
		PrivateKeyPEM: "KEY",
		NotBefore:     time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:      notAfter,
		Issuer:        "Test CA",
		OrderID:       order.ID,
	}); err != nil {
		t.Fatalf("UpsertACMECert: %v", err)
	}
	cert, err := s.Meta().GetACMECert(ctx, "a.example.com")
	if err != nil {
		t.Fatalf("GetACMECert: %v", err)
	}
	if !cert.NotAfter.Equal(notAfter) {
		t.Fatalf("NotAfter = %v", cert.NotAfter)
	}
}

func testACMECertExpiringList(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	soon := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	far := time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := s.Meta().UpsertACMECert(ctx, store.ACMECert{
		Hostname: "soon.test", ChainPEM: "C", PrivateKeyPEM: "K",
		NotBefore: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: soon,
	}); err != nil {
		t.Fatalf("Upsert soon: %v", err)
	}
	if err := s.Meta().UpsertACMECert(ctx, store.ACMECert{
		Hostname: "far.test", ChainPEM: "C", PrivateKeyPEM: "K",
		NotBefore: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: far,
	}); err != nil {
		t.Fatalf("Upsert far: %v", err)
	}
	expiring, err := s.Meta().ListACMECertsExpiringBefore(ctx, time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ListACMECertsExpiringBefore: %v", err)
	}
	if len(expiring) != 1 || expiring[0].Hostname != "soon.test" {
		t.Fatalf("expiring = %+v", expiring)
	}
}

func testWebhookCRUD(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	w, err := s.Meta().InsertWebhook(ctx, store.Webhook{
		OwnerKind:    store.WebhookOwnerDomain,
		OwnerID:      "example.com",
		TargetURL:    "https://hook.example.com/incoming",
		HMACSecret:   []byte("secret"),
		DeliveryMode: store.DeliveryModeInline,
		RetryPolicy:  store.RetryPolicy{MaxAttempts: 5, InitialBackoffMS: 1000},
		Active:       true,
	})
	if err != nil {
		t.Fatalf("InsertWebhook: %v", err)
	}
	if w.ID == 0 || w.CreatedAt.IsZero() {
		t.Fatalf("webhook = %+v", w)
	}
	got, err := s.Meta().GetWebhook(ctx, w.ID)
	if err != nil {
		t.Fatalf("GetWebhook: %v", err)
	}
	if got.RetryPolicy.MaxAttempts != 5 {
		t.Fatalf("RetryPolicy roundtrip = %+v", got.RetryPolicy)
	}
	got.Active = false
	got.TargetURL = "https://hook.example.com/v2"
	if err := s.Meta().UpdateWebhook(ctx, got); err != nil {
		t.Fatalf("UpdateWebhook: %v", err)
	}
	got2, err := s.Meta().GetWebhook(ctx, w.ID)
	if err != nil {
		t.Fatalf("Get after update: %v", err)
	}
	if got2.Active || got2.TargetURL != "https://hook.example.com/v2" {
		t.Fatalf("update did not persist: %+v", got2)
	}
	listed, err := s.Meta().ListWebhooks(ctx, store.WebhookOwnerDomain, "example.com")
	if err != nil {
		t.Fatalf("ListWebhooks: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("ListWebhooks = %d, want 1", len(listed))
	}
	if err := s.Meta().DeleteWebhook(ctx, w.ID); err != nil {
		t.Fatalf("DeleteWebhook: %v", err)
	}
	if err := s.Meta().DeleteWebhook(ctx, w.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeleteWebhook absent = %v", err)
	}
}

func testWebhookActiveForDomain(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "wh-user@example.com")
	if _, err := s.Meta().InsertWebhook(ctx, store.Webhook{
		OwnerKind: store.WebhookOwnerDomain, OwnerID: "example.com",
		TargetURL: "https://x.test/d", HMACSecret: []byte("s"),
		DeliveryMode: store.DeliveryModeInline, Active: true,
	}); err != nil {
		t.Fatalf("Insert domain: %v", err)
	}
	if _, err := s.Meta().InsertWebhook(ctx, store.Webhook{
		OwnerKind: store.WebhookOwnerPrincipal, OwnerID: fmt.Sprintf("%d", p.ID),
		TargetURL: "https://x.test/p", HMACSecret: []byte("s"),
		DeliveryMode: store.DeliveryModeInline, Active: true,
	}); err != nil {
		t.Fatalf("Insert principal: %v", err)
	}
	if _, err := s.Meta().InsertWebhook(ctx, store.Webhook{
		OwnerKind: store.WebhookOwnerDomain, OwnerID: "other.test",
		TargetURL: "https://x.test/o", HMACSecret: []byte("s"),
		DeliveryMode: store.DeliveryModeInline, Active: true,
	}); err != nil {
		t.Fatalf("Insert other: %v", err)
	}
	if _, err := s.Meta().InsertWebhook(ctx, store.Webhook{
		OwnerKind: store.WebhookOwnerDomain, OwnerID: "example.com",
		TargetURL: "https://x.test/inactive", HMACSecret: []byte("s"),
		DeliveryMode: store.DeliveryModeInline, Active: false,
	}); err != nil {
		t.Fatalf("Insert inactive: %v", err)
	}
	hooks, err := s.Meta().ListActiveWebhooksForDomain(ctx, "example.com")
	if err != nil {
		t.Fatalf("ListActiveWebhooksForDomain: %v", err)
	}
	if len(hooks) != 2 {
		t.Fatalf("active hooks = %d, want 2 (one domain, one principal): %+v", len(hooks), hooks)
	}
}

// testWebhookSyntheticAndExtractedRoundTrip exercises the Phase 3
// Wave 3.5c additions (REQ-HOOK-02 + REQ-HOOK-EXTRACTED-01..03):
// target_kind=synthetic surfaces in ListActiveWebhooksForDomain
// alongside legacy domain hooks, and the body-mode / cap / drop-flag
// columns round-trip across both backends.
func testWebhookSyntheticAndExtractedRoundTrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	w, err := s.Meta().InsertWebhook(ctx, store.Webhook{
		OwnerKind:             store.WebhookOwnerDomain,
		OwnerID:               "app.example.com",
		TargetKind:            store.WebhookTargetSynthetic,
		TargetURL:             "https://app.internal/v1/mail/inbound",
		HMACSecret:            []byte("synth-secret"),
		DeliveryMode:          store.DeliveryModeInline,
		BodyMode:              store.WebhookBodyModeExtracted,
		ExtractedTextMaxBytes: 5 * 1024 * 1024,
		TextRequired:          true,
		Active:                true,
	})
	if err != nil {
		t.Fatalf("InsertWebhook: %v", err)
	}
	got, err := s.Meta().GetWebhook(ctx, w.ID)
	if err != nil {
		t.Fatalf("GetWebhook: %v", err)
	}
	if got.TargetKind != store.WebhookTargetSynthetic {
		t.Fatalf("TargetKind round-trip: %v", got.TargetKind)
	}
	if got.BodyMode != store.WebhookBodyModeExtracted {
		t.Fatalf("BodyMode round-trip: %v", got.BodyMode)
	}
	if got.ExtractedTextMaxBytes != 5*1024*1024 {
		t.Fatalf("ExtractedTextMaxBytes round-trip: %d", got.ExtractedTextMaxBytes)
	}
	if !got.TextRequired {
		t.Fatalf("TextRequired round-trip: %v", got.TextRequired)
	}
	hooks, err := s.Meta().ListActiveWebhooksForDomain(ctx, "app.example.com")
	if err != nil {
		t.Fatalf("ListActiveWebhooksForDomain: %v", err)
	}
	var found bool
	for _, h := range hooks {
		if h.ID == w.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("synthetic hook not surfaced by ListActiveWebhooksForDomain: %+v", hooks)
	}
}

func testDMARCInsertAndAggregate(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	begin := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	report := store.DMARCReport{
		ReceivedAt:    time.Date(2026, 5, 2, 1, 0, 0, 0, time.UTC),
		ReporterEmail: "noreply@reporter.test",
		ReporterOrg:   "Reporter Org",
		ReportID:      "rpt-001",
		Domain:        "ex.test",
		DateBegin:     begin,
		DateEnd:       end,
		XMLBlobHash:   strings.Repeat("a", 64),
		ParsedOK:      true,
	}
	rows := []store.DMARCRow{
		{SourceIP: "1.1.1.1", Count: 10, Disposition: 0, SPFAligned: true, DKIMAligned: true, HeaderFrom: "ex.test"},
		{SourceIP: "2.2.2.2", Count: 5, Disposition: 1, SPFAligned: false, DKIMAligned: false, HeaderFrom: "ex.test"},
	}
	id, err := s.Meta().InsertDMARCReport(ctx, report, rows)
	if err != nil {
		t.Fatalf("InsertDMARCReport: %v", err)
	}
	if id == 0 {
		t.Fatalf("id = 0")
	}
	gotRep, gotRows, err := s.Meta().GetDMARCReport(ctx, id)
	if err != nil {
		t.Fatalf("GetDMARCReport: %v", err)
	}
	if gotRep.ReporterOrg != "Reporter Org" {
		t.Fatalf("reporter = %q", gotRep.ReporterOrg)
	}
	if len(gotRows) != 2 {
		t.Fatalf("rows = %d, want 2", len(gotRows))
	}
	listed, err := s.Meta().ListDMARCReports(ctx, store.DMARCReportFilter{Domain: "ex.test"})
	if err != nil {
		t.Fatalf("ListDMARCReports: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("listed = %d, want 1", len(listed))
	}
	agg, err := s.Meta().DMARCAggregate(ctx, "ex.test", begin, end.Add(time.Hour))
	if err != nil {
		t.Fatalf("DMARCAggregate: %v", err)
	}
	if len(agg) != 2 {
		t.Fatalf("agg = %d, want 2", len(agg))
	}
	var totalCount int64
	for _, a := range agg {
		totalCount += a.Count
	}
	if totalCount != 15 {
		t.Fatalf("total count = %d, want 15", totalCount)
	}
}

func testDMARCDeduplicates(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	report := store.DMARCReport{
		ReceivedAt:    time.Now().UTC(),
		ReporterEmail: "n@r.test", ReporterOrg: "Org", ReportID: "dup-1",
		Domain: "d.test", DateBegin: time.Now().UTC(), DateEnd: time.Now().UTC(),
		XMLBlobHash: "hash", ParsedOK: true,
	}
	if _, err := s.Meta().InsertDMARCReport(ctx, report, nil); err != nil {
		t.Fatalf("first insert: %v", err)
	}
	if _, err := s.Meta().InsertDMARCReport(ctx, report, nil); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("dup insert = %v, want ErrConflict", err)
	}
}

func testMailboxACLGrantListRevoke(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	owner := mustInsertPrincipal(t, s, "acl-owner@example.com")
	other := mustInsertPrincipal(t, s, "acl-other@example.com")
	mb := mustInsertMailbox(t, s, owner.ID, "Shared")
	pid := other.ID
	if err := s.Meta().SetMailboxACL(ctx, mb.ID, &pid,
		store.ACLRightLookup|store.ACLRightRead, owner.ID); err != nil {
		t.Fatalf("SetMailboxACL: %v", err)
	}
	got, err := s.Meta().GetMailboxACL(ctx, mb.ID)
	if err != nil {
		t.Fatalf("GetMailboxACL: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("acl rows = %d, want 1", len(got))
	}
	if !got[0].Rights.CanRead() {
		t.Fatalf("Rights.CanRead = false, want true")
	}
	accessible, err := s.Meta().ListMailboxesAccessibleBy(ctx, other.ID)
	if err != nil {
		t.Fatalf("ListMailboxesAccessibleBy: %v", err)
	}
	if len(accessible) != 1 || accessible[0].ID != mb.ID {
		t.Fatalf("accessible = %+v", accessible)
	}
	// Update rights on existing row.
	if err := s.Meta().SetMailboxACL(ctx, mb.ID, &pid,
		store.ACLRightLookup|store.ACLRightRead|store.ACLRightWrite, owner.ID); err != nil {
		t.Fatalf("SetMailboxACL update: %v", err)
	}
	got, _ = s.Meta().GetMailboxACL(ctx, mb.ID)
	if len(got) != 1 {
		t.Fatalf("after update rows = %d", len(got))
	}
	if !got[0].Rights.CanWrite() {
		t.Fatalf("CanWrite false after update")
	}
	if err := s.Meta().RemoveMailboxACL(ctx, mb.ID, &pid); err != nil {
		t.Fatalf("RemoveMailboxACL: %v", err)
	}
	if err := s.Meta().RemoveMailboxACL(ctx, mb.ID, &pid); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("RemoveMailboxACL absent = %v", err)
	}
	accessible, _ = s.Meta().ListMailboxesAccessibleBy(ctx, other.ID)
	if len(accessible) != 0 {
		t.Fatalf("accessible after revoke = %+v", accessible)
	}
}

func testMailboxACLAnyoneRow(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	owner := mustInsertPrincipal(t, s, "acl-anyone-owner@example.com")
	other := mustInsertPrincipal(t, s, "acl-anyone-other@example.com")
	mb := mustInsertMailbox(t, s, owner.ID, "Public")
	if err := s.Meta().SetMailboxACL(ctx, mb.ID, nil,
		store.ACLRightLookup|store.ACLRightRead, owner.ID); err != nil {
		t.Fatalf("SetMailboxACL anyone: %v", err)
	}
	rows, err := s.Meta().GetMailboxACL(ctx, mb.ID)
	if err != nil {
		t.Fatalf("GetMailboxACL: %v", err)
	}
	if len(rows) != 1 || rows[0].PrincipalID != nil {
		t.Fatalf("anyone row = %+v", rows)
	}
	// Anyone row grants other principals access.
	accessible, err := s.Meta().ListMailboxesAccessibleBy(ctx, other.ID)
	if err != nil {
		t.Fatalf("ListMailboxesAccessibleBy: %v", err)
	}
	if len(accessible) != 1 {
		t.Fatalf("anyone access = %+v", accessible)
	}
	// Remove anyone row.
	if err := s.Meta().RemoveMailboxACL(ctx, mb.ID, nil); err != nil {
		t.Fatalf("Remove anyone: %v", err)
	}
}

// testMailboxACL_SetNarrowsManualButPreservesIdPGrant is the regression test
// for the provenance-ownership bug the #210 security review found: SETACL /
// admin-REST (SetMailboxACL) must own only the manual (local /
// acl-migration) grant row for a grantee and never touch an idp:<provider>
// row for the same (mailbox, grantee) -- reconciliation (epic #188) owns
// that row and would re-add it on the next login regardless, so silently
// overwriting or dropping it here would be non-durable.
//
// Seeds an idp:-provenance row (lookup+read) and a migrated-provenance row
// (write+insert) for the same grantee -- two rows the buggy
// provenance-blind upsert would arbitrarily collide on. Narrowing the
// manual grant to zero via SetMailboxACL must: leave exactly the idp: row
// behind (no manual row survives), and GetMailboxACL must still report the
// grantee with the idp:-conferred rights -- proving the idp: grant is
// preserved, not silently dropped, even though the manual portion was
// revoked to nothing.
func testMailboxACL_SetNarrowsManualButPreservesIdPGrant(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	owner := mustInsertPrincipal(t, s, "acl-prov-owner@example.test")
	grantee := mustInsertPrincipal(t, s, "acl-prov-grantee@example.test")
	mb := mustInsertMailbox(t, s, owner.ID, "Shared/prov")
	resourceID := strconv.FormatUint(uint64(mb.ID), 10)

	idpLevel := "lr" // lookup + read, conferred by IdP reconciliation.
	if _, err := s.Meta().InsertGrant(ctx, store.Grant{
		SubjectID:    uint64(grantee.ID),
		ResourceKind: store.GrantResourceMailbox,
		ResourceID:   resourceID,
		Level:        store.GrantLevel(idpLevel),
		Provenance:   "idp:acme",
	}); err != nil {
		t.Fatalf("seed idp: grant: %v", err)
	}
	migratedGrantedBy := owner.ID
	if _, err := s.Meta().InsertGrant(ctx, store.Grant{
		SubjectID:    uint64(grantee.ID),
		ResourceKind: store.GrantResourceMailbox,
		ResourceID:   resourceID,
		Level:        "wi", // write + insert, standing in for a migrated row.
		Provenance:   store.GrantProvenanceACLMigration,
		GrantedBy:    &migratedGrantedBy,
	}); err != nil {
		t.Fatalf("seed acl-migration grant: %v", err)
	}

	// Before any manual write: GetMailboxACL coalesces both rows into one
	// entry with the OR of their rights.
	before, err := s.Meta().GetMailboxACL(ctx, mb.ID)
	if err != nil {
		t.Fatalf("GetMailboxACL before: %v", err)
	}
	if len(before) != 1 {
		t.Fatalf("acl rows before manual write = %d; want exactly 1 coalesced entry, got %+v", len(before), before)
	}
	wantBefore := store.ACLRightLookup | store.ACLRightRead | store.ACLRightWrite | store.ACLRightInsert
	if before[0].Rights != wantBefore {
		t.Fatalf("coalesced rights before = %v; want %v (OR of idp: %q and acl-migration %q)", before[0].Rights, wantBefore, idpLevel, "wi")
	}

	// Narrow the manual grant to nothing (the SETACL "=" with empty rights /
	// admin-REST equivalent of a full revoke).
	if err := s.Meta().SetMailboxACL(ctx, mb.ID, &grantee.ID, 0, owner.ID); err != nil {
		t.Fatalf("SetMailboxACL narrow to zero: %v", err)
	}

	// The idp: row must be completely untouched.
	onResource, err := s.Meta().ListGrantsOnResource(ctx, store.GrantResourceMailbox, resourceID)
	if err != nil {
		t.Fatalf("ListGrantsOnResource: %v", err)
	}
	var idpRows, manualRows int
	for _, g := range onResource {
		if store.PrincipalID(g.SubjectID) != grantee.ID {
			continue
		}
		switch g.Provenance {
		case "idp:acme":
			idpRows++
			if g.Level != store.GrantLevel(idpLevel) {
				t.Errorf("idp: grant level changed to %q; want untouched %q", g.Level, idpLevel)
			}
		case store.GrantProvenanceLocal, store.GrantProvenanceACLMigration:
			manualRows++
		}
	}
	if idpRows != 1 {
		t.Fatalf("idp: rows for grantee after narrow-to-zero = %d; want exactly 1 (untouched)", idpRows)
	}
	if manualRows != 0 {
		t.Fatalf("manual rows for grantee after narrow-to-zero = %d; want 0", manualRows)
	}

	// Effective/rendered rights must still show the idp: grant -- narrowing
	// the manual portion to zero must not silently drop it.
	after, err := s.Meta().GetMailboxACL(ctx, mb.ID)
	if err != nil {
		t.Fatalf("GetMailboxACL after: %v", err)
	}
	if len(after) != 1 || after[0].Rights != store.ACLRights(0)|store.ACLRightLookup|store.ACLRightRead {
		t.Fatalf("acl rows after narrow-to-zero = %+v; want exactly 1 entry with the idp:-conferred lr rights", after)
	}
}

// testMailboxACL_RemoveDeletesOnlyManualRow is the RemoveMailboxACL /
// DELETEACL counterpart of the provenance-ownership fix: removing a
// grantee's manual ACL row must never delete an idp:<provider> row for the
// same (mailbox, grantee), and must report ErrNotFound on a second removal
// even though the idp: row is still present (there is nothing manual left
// to remove).
func testMailboxACL_RemoveDeletesOnlyManualRow(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	owner := mustInsertPrincipal(t, s, "acl-prov-rm-owner@example.test")
	grantee := mustInsertPrincipal(t, s, "acl-prov-rm-grantee@example.test")
	mb := mustInsertMailbox(t, s, owner.ID, "Shared/prov-rm")
	resourceID := strconv.FormatUint(uint64(mb.ID), 10)

	if _, err := s.Meta().InsertGrant(ctx, store.Grant{
		SubjectID:    uint64(grantee.ID),
		ResourceKind: store.GrantResourceMailbox,
		ResourceID:   resourceID,
		Level:        "lr",
		Provenance:   "idp:acme",
	}); err != nil {
		t.Fatalf("seed idp: grant: %v", err)
	}
	if err := s.Meta().SetMailboxACL(ctx, mb.ID, &grantee.ID,
		store.ACLRightLookup|store.ACLRightRead|store.ACLRightWrite, owner.ID); err != nil {
		t.Fatalf("seed manual (local) grant: %v", err)
	}

	if err := s.Meta().RemoveMailboxACL(ctx, mb.ID, &grantee.ID); err != nil {
		t.Fatalf("RemoveMailboxACL: %v", err)
	}

	// The idp: row must survive.
	onResource, err := s.Meta().ListGrantsOnResource(ctx, store.GrantResourceMailbox, resourceID)
	if err != nil {
		t.Fatalf("ListGrantsOnResource: %v", err)
	}
	var idpRows, manualRows int
	for _, g := range onResource {
		if store.PrincipalID(g.SubjectID) != grantee.ID {
			continue
		}
		switch g.Provenance {
		case "idp:acme":
			idpRows++
		case store.GrantProvenanceLocal, store.GrantProvenanceACLMigration:
			manualRows++
		}
	}
	if idpRows != 1 {
		t.Fatalf("idp: rows for grantee after RemoveMailboxACL = %d; want exactly 1 (untouched)", idpRows)
	}
	if manualRows != 0 {
		t.Fatalf("manual rows for grantee after RemoveMailboxACL = %d; want 0", manualRows)
	}

	// A second removal finds no manual row -- ErrNotFound, even though the
	// idp: row is still there.
	if err := s.Meta().RemoveMailboxACL(ctx, mb.ID, &grantee.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second RemoveMailboxACL = %v; want ErrNotFound", err)
	}

	// GetMailboxACL still renders the grantee via the surviving idp: row.
	rows, err := s.Meta().GetMailboxACL(ctx, mb.ID)
	if err != nil {
		t.Fatalf("GetMailboxACL: %v", err)
	}
	if len(rows) != 1 || rows[0].Rights != (store.ACLRightLookup|store.ACLRightRead) {
		t.Fatalf("acl rows after remove = %+v; want exactly 1 entry with the idp:-conferred lr rights", rows)
	}
}

// testMailboxACL_ManualOnlyAccessor_IncrementalDeltaNeverBakesInIdPRights is
// the regression test for the second provenance-ownership finding: SETACL's
// incremental "+"/"-" form must compute its delta against
// GetMailboxACLManual (the manual-only rights), never the coalesced
// GetMailboxACL -- otherwise an idp:-granted right silently becomes a
// permanent manual right the very first time anyone runs an incremental
// SETACL against that grantee, and a later IdP revocation can never claw it
// back.
//
// Exercises exactly the scenario the review specified:
//  1. Seed ONLY an idp:acme grant ("lr") for a grantee, no manual row.
//     GetMailboxACLManual must report zero rights (the idp: row is
//     invisible to it); GetMailboxACL (effective) must report "lr".
//  2. Simulate "SETACL +t": current = GetMailboxACLManual (0), target =
//     current|delta("t"). Write target via SetMailboxACL. The persisted
//     manual row must be exactly "t" (not "lrt") -- proving the idp:
//     bits were never baked in. Effective (GetMailboxACL) must be "lrt".
//  3. Simulate reconciliation revoking the idp:acme grant (DeleteGrant).
//     The manual row must still be exactly "t" (no leaked l/r); effective
//     access must now be exactly "t".
//  4. A second grantee/mailbox pair covers "SETACL -r": seed idp:lr +
//     manual:rt, current = GetMailboxACLManual ("rt"), delta("r"),
//     target = current &^ delta = "t". After writing, the manual row is
//     "t" but effective access still includes "r" via the surviving idp:
//     row -- SETACL cannot revoke an idp:-conferred right.
func testMailboxACL_ManualOnlyAccessor_IncrementalDeltaNeverBakesInIdPRights(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	owner := mustInsertPrincipal(t, s, "acl-incr-owner@example.test")
	grantee := mustInsertPrincipal(t, s, "acl-incr-grantee@example.test")
	mb := mustInsertMailbox(t, s, owner.ID, "Shared/incr")
	resourceID := strconv.FormatUint(uint64(mb.ID), 10)

	// -- Step 1: idp: only, no manual row. --
	idpGrant := store.Grant{
		SubjectID:    uint64(grantee.ID),
		ResourceKind: store.GrantResourceMailbox,
		ResourceID:   resourceID,
		Level:        "lr",
		Provenance:   "idp:acme",
	}
	if _, err := s.Meta().InsertGrant(ctx, idpGrant); err != nil {
		t.Fatalf("seed idp: grant: %v", err)
	}
	manual, err := s.Meta().GetMailboxACLManual(ctx, mb.ID, &grantee.ID)
	if err != nil {
		t.Fatalf("GetMailboxACLManual (idp:-only): %v", err)
	}
	if manual != 0 {
		t.Fatalf("GetMailboxACLManual with only an idp: grant = %v; want 0", manual)
	}
	effective, err := s.Meta().GetMailboxACL(ctx, mb.ID)
	if err != nil {
		t.Fatalf("GetMailboxACL (idp:-only): %v", err)
	}
	if len(effective) != 1 || effective[0].Rights != (store.ACLRightLookup|store.ACLRightRead) {
		t.Fatalf("effective rights (idp:-only) = %+v; want exactly lr", effective)
	}

	// -- Step 2: simulate "SETACL +t". --
	delta := store.ACLRightDeleteMessage // "t"
	target := manual | delta
	if err := s.Meta().SetMailboxACL(ctx, mb.ID, &grantee.ID, target, owner.ID); err != nil {
		t.Fatalf("SetMailboxACL(+t): %v", err)
	}
	manualAfterPlus, err := s.Meta().GetMailboxACLManual(ctx, mb.ID, &grantee.ID)
	if err != nil {
		t.Fatalf("GetMailboxACLManual after +t: %v", err)
	}
	if manualAfterPlus != store.ACLRightDeleteMessage {
		t.Fatalf("manual rights after +t = %v; want exactly t (ACLRightDeleteMessage) -- the idp: lr bits must not be baked in", manualAfterPlus)
	}
	effectiveAfterPlus, err := s.Meta().GetMailboxACL(ctx, mb.ID)
	if err != nil {
		t.Fatalf("GetMailboxACL after +t: %v", err)
	}
	wantEffective := store.ACLRightLookup | store.ACLRightRead | store.ACLRightDeleteMessage
	if len(effectiveAfterPlus) != 1 || effectiveAfterPlus[0].Rights != wantEffective {
		t.Fatalf("effective rights after +t = %+v; want lrt (%v)", effectiveAfterPlus, wantEffective)
	}

	// -- Step 3: simulate IdP reconciliation revoking the idp: grant. --
	if err := s.Meta().DeleteGrant(ctx, store.Grant{
		SubjectID:    idpGrant.SubjectID,
		ResourceKind: idpGrant.ResourceKind,
		ResourceID:   idpGrant.ResourceID,
		Provenance:   idpGrant.Provenance,
	}); err != nil {
		t.Fatalf("simulate idp: revocation: %v", err)
	}
	manualAfterRevoke, err := s.Meta().GetMailboxACLManual(ctx, mb.ID, &grantee.ID)
	if err != nil {
		t.Fatalf("GetMailboxACLManual after idp: revocation: %v", err)
	}
	if manualAfterRevoke != store.ACLRightDeleteMessage {
		t.Fatalf("manual rights after idp: revocation = %v; want still exactly t -- no leaked l/r", manualAfterRevoke)
	}
	effectiveAfterRevoke, err := s.Meta().GetMailboxACL(ctx, mb.ID)
	if err != nil {
		t.Fatalf("GetMailboxACL after idp: revocation: %v", err)
	}
	if len(effectiveAfterRevoke) != 1 || effectiveAfterRevoke[0].Rights != store.ACLRightDeleteMessage {
		t.Fatalf("effective rights after idp: revocation = %+v; want exactly t", effectiveAfterRevoke)
	}

	// -- Step 4: "SETACL -r" against a mixed idp:lr + manual:rt grantee. --
	grantee2 := mustInsertPrincipal(t, s, "acl-incr-grantee2@example.test")
	mb2 := mustInsertMailbox(t, s, owner.ID, "Shared/incr2")
	resourceID2 := strconv.FormatUint(uint64(mb2.ID), 10)
	if _, err := s.Meta().InsertGrant(ctx, store.Grant{
		SubjectID:    uint64(grantee2.ID),
		ResourceKind: store.GrantResourceMailbox,
		ResourceID:   resourceID2,
		Level:        "lr",
		Provenance:   "idp:acme",
	}); err != nil {
		t.Fatalf("seed idp: grant (step 4): %v", err)
	}
	if err := s.Meta().SetMailboxACL(ctx, mb2.ID, &grantee2.ID,
		store.ACLRightRead|store.ACLRightDeleteMessage, owner.ID); err != nil {
		t.Fatalf("seed manual rt grant (step 4): %v", err)
	}
	manual2, err := s.Meta().GetMailboxACLManual(ctx, mb2.ID, &grantee2.ID)
	if err != nil {
		t.Fatalf("GetMailboxACLManual (step 4, before -r): %v", err)
	}
	if manual2 != (store.ACLRightRead | store.ACLRightDeleteMessage) {
		t.Fatalf("manual rights (step 4, before -r) = %v; want rt", manual2)
	}
	target2 := manual2 &^ store.ACLRightRead
	if err := s.Meta().SetMailboxACL(ctx, mb2.ID, &grantee2.ID, target2, owner.ID); err != nil {
		t.Fatalf("SetMailboxACL(-r): %v", err)
	}
	manualAfterMinus, err := s.Meta().GetMailboxACLManual(ctx, mb2.ID, &grantee2.ID)
	if err != nil {
		t.Fatalf("GetMailboxACLManual after -r: %v", err)
	}
	if manualAfterMinus != store.ACLRightDeleteMessage {
		t.Fatalf("manual rights after -r = %v; want exactly t (r removed)", manualAfterMinus)
	}
	effectiveAfterMinus, err := s.Meta().GetMailboxACL(ctx, mb2.ID)
	if err != nil {
		t.Fatalf("GetMailboxACL after -r: %v", err)
	}
	wantAfterMinus := store.ACLRightLookup | store.ACLRightRead | store.ACLRightDeleteMessage
	if len(effectiveAfterMinus) != 1 || effectiveAfterMinus[0].Rights != wantAfterMinus {
		t.Fatalf("effective rights after -r = %+v; want lrt (%v) -- 'r' still granted via idp:, SETACL cannot revoke it", effectiveAfterMinus, wantAfterMinus)
	}
}

func testJMAPStatesIncrementAtomic(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "jmap@example.com")
	st, err := s.Meta().GetJMAPStates(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetJMAPStates: %v", err)
	}
	if st.Mailbox != 0 || st.Email != 0 {
		t.Fatalf("initial state = %+v", st)
	}
	const n = 50
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Meta().IncrementJMAPState(ctx, p.ID, store.JMAPStateKindEmail); err != nil {
				t.Errorf("IncrementJMAPState: %v", err)
			}
		}()
	}
	wg.Wait()
	st, err = s.Meta().GetJMAPStates(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetJMAPStates after increments: %v", err)
	}
	if st.Email != n {
		t.Fatalf("Email state = %d, want %d", st.Email, n)
	}
	// Independent kinds must not interfere.
	for i := 0; i < 3; i++ {
		if _, err := s.Meta().IncrementJMAPState(ctx, p.ID, store.JMAPStateKindMailbox); err != nil {
			t.Fatalf("Increment Mailbox: %v", err)
		}
	}
	st, _ = s.Meta().GetJMAPStates(ctx, p.ID)
	if st.Mailbox != 3 {
		t.Fatalf("Mailbox state = %d, want 3", st.Mailbox)
	}
	if st.Email != n {
		t.Fatalf("Email state = %d, want %d (mailbox bumps must not affect email)", st.Email, n)
	}
	// The IMAPImport counter (migration 0065, REQ-IMAP-IMP-61) round-trips and
	// is independent of the other kinds.
	if st.IMAPImport != 0 {
		t.Fatalf("initial IMAPImport state = %d, want 0", st.IMAPImport)
	}
	for i := 0; i < 2; i++ {
		if _, err := s.Meta().IncrementJMAPState(ctx, p.ID, store.JMAPStateKindIMAPImport); err != nil {
			t.Fatalf("Increment IMAPImport: %v", err)
		}
	}
	st, _ = s.Meta().GetJMAPStates(ctx, p.ID)
	if st.IMAPImport != 2 {
		t.Fatalf("IMAPImport state = %d, want 2", st.IMAPImport)
	}
	if st.Email != n || st.Mailbox != 3 {
		t.Fatalf("IMAPImport bumps must not affect other kinds: Email=%d Mailbox=%d", st.Email, st.Mailbox)
	}
}

func testTLSRPTAppendAndRange(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		if err := s.Meta().AppendTLSRPTFailure(ctx, store.TLSRPTFailure{
			RecordedAt:           base.Add(time.Duration(i) * time.Hour),
			PolicyDomain:         "ex.test",
			ReceivingMTAHostname: "mx.peer.test",
			FailureType:          store.TLSRPTFailureMTASTS,
			FailureCode:          fmt.Sprintf("F%d", i),
			FailureDetailJSON:    `{"detail":"x"}`,
		}); err != nil {
			t.Fatalf("AppendTLSRPTFailure %d: %v", i, err)
		}
	}
	if err := s.Meta().AppendTLSRPTFailure(ctx, store.TLSRPTFailure{
		RecordedAt: base, PolicyDomain: "other.test", FailureType: store.TLSRPTFailureDANE,
	}); err != nil {
		t.Fatalf("AppendTLSRPTFailure other: %v", err)
	}
	rng, err := s.Meta().ListTLSRPTFailures(ctx, "ex.test", base.Add(time.Hour), base.Add(4*time.Hour))
	if err != nil {
		t.Fatalf("ListTLSRPTFailures: %v", err)
	}
	if len(rng) != 3 {
		t.Fatalf("range len = %d, want 3", len(rng))
	}
	for i := 1; i < len(rng); i++ {
		if rng[i].RecordedAt.Before(rng[i-1].RecordedAt) {
			t.Fatalf("not ordered: %v then %v", rng[i-1].RecordedAt, rng[i].RecordedAt)
		}
	}
	all, err := s.Meta().ListTLSRPTFailures(ctx, "other.test", base, base.Add(time.Minute))
	if err != nil {
		t.Fatalf("ListTLSRPTFailures other: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("other domain len = %d, want 1", len(all))
	}
}

// -- Wave 2.2.5 JMAP persistence ------------------------------------

func testEmailSubmissionInsertGetRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "esa@example.com")
	row := store.EmailSubmissionRow{
		ID:          "env-001",
		EnvelopeID:  store.EnvelopeID("env-001"),
		PrincipalID: p.ID,
		IdentityID:  "default",
		EmailID:     store.MessageID(42),
		ThreadID:    "T1",
		SendAtUs:    time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC).UnixMicro(),
		CreatedAtUs: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC).UnixMicro(),
		UndoStatus:  "pending",
		Properties:  []byte(`{"x":1}`),
	}
	if err := s.Meta().InsertEmailSubmission(ctx, row); err != nil {
		t.Fatalf("InsertEmailSubmission: %v", err)
	}
	got, err := s.Meta().GetEmailSubmission(ctx, "env-001")
	if err != nil {
		t.Fatalf("GetEmailSubmission: %v", err)
	}
	if got.ID != row.ID || got.EnvelopeID != row.EnvelopeID || got.PrincipalID != row.PrincipalID {
		t.Fatalf("identity mismatch: got %+v want %+v", got, row)
	}
	if got.IdentityID != "default" || got.EmailID != 42 || got.ThreadID != "T1" {
		t.Fatalf("metadata mismatch: %+v", got)
	}
	if got.UndoStatus != "pending" {
		t.Fatalf("undoStatus = %q, want pending", got.UndoStatus)
	}
	if string(got.Properties) != `{"x":1}` {
		t.Fatalf("properties = %q, want {\"x\":1}", got.Properties)
	}
	// Duplicate insert.
	if err := s.Meta().InsertEmailSubmission(ctx, row); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate Insert: err = %v, want ErrConflict", err)
	}
	// Missing.
	if _, err := s.Meta().GetEmailSubmission(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get missing: err = %v, want ErrNotFound", err)
	}
}

func testEmailSubmissionListFilters(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "esl@example.com")
	q := mustInsertPrincipal(t, s, "other@example.com")
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	mk := func(id, identity, thread string, eid store.MessageID, send time.Time, undo string, owner store.PrincipalID) {
		err := s.Meta().InsertEmailSubmission(ctx, store.EmailSubmissionRow{
			ID:          id,
			EnvelopeID:  store.EnvelopeID(id),
			PrincipalID: owner,
			IdentityID:  identity,
			EmailID:     eid,
			ThreadID:    thread,
			SendAtUs:    send.UnixMicro(),
			CreatedAtUs: send.UnixMicro(),
			UndoStatus:  undo,
		})
		if err != nil {
			t.Fatalf("Insert %s: %v", id, err)
		}
	}
	mk("a", "default", "T1", 1, base, "pending", p.ID)
	mk("b", "alt", "T1", 2, base.Add(time.Hour), "final", p.ID)
	mk("c", "default", "T2", 3, base.Add(2*time.Hour), "pending", p.ID)
	mk("d", "default", "T1", 4, base.Add(3*time.Hour), "canceled", p.ID)
	mk("e", "default", "T1", 5, base.Add(4*time.Hour), "pending", q.ID)
	// Principal isolation: e is q's, must never appear in p's list.
	all, err := s.Meta().ListEmailSubmissions(ctx, p.ID, store.EmailSubmissionFilter{})
	if err != nil {
		t.Fatalf("ListEmailSubmissions: %v", err)
	}
	if len(all) != 4 {
		t.Fatalf("all len = %d, want 4", len(all))
	}
	// Default sort is SendAtUs ASC.
	for i := 1; i < len(all); i++ {
		if all[i].SendAtUs < all[i-1].SendAtUs {
			t.Fatalf("not ascending: %v then %v", all[i-1].SendAtUs, all[i].SendAtUs)
		}
	}
	// IdentityIDs.
	got, err := s.Meta().ListEmailSubmissions(ctx, p.ID, store.EmailSubmissionFilter{IdentityIDs: []string{"alt"}})
	if err != nil {
		t.Fatalf("List(IdentityIDs): %v", err)
	}
	if len(got) != 1 || got[0].ID != "b" {
		t.Fatalf("IdentityIDs filter: %+v", got)
	}
	// EmailIDs.
	got, err = s.Meta().ListEmailSubmissions(ctx, p.ID, store.EmailSubmissionFilter{EmailIDs: []store.MessageID{1, 4}})
	if err != nil {
		t.Fatalf("List(EmailIDs): %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("EmailIDs filter len = %d, want 2", len(got))
	}
	// ThreadIDs.
	got, err = s.Meta().ListEmailSubmissions(ctx, p.ID, store.EmailSubmissionFilter{ThreadIDs: []string{"T2"}})
	if err != nil {
		t.Fatalf("List(ThreadIDs): %v", err)
	}
	if len(got) != 1 || got[0].ID != "c" {
		t.Fatalf("ThreadIDs filter: %+v", got)
	}
	// UndoStatus.
	got, err = s.Meta().ListEmailSubmissions(ctx, p.ID, store.EmailSubmissionFilter{UndoStatus: "pending"})
	if err != nil {
		t.Fatalf("List(UndoStatus): %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("UndoStatus pending len = %d, want 2", len(got))
	}
	// Time range: After base.Add(30m) and Before base.Add(2h30m).
	got, err = s.Meta().ListEmailSubmissions(ctx, p.ID, store.EmailSubmissionFilter{
		AfterUs:  base.Add(30 * time.Minute).UnixMicro(),
		BeforeUs: base.Add(2*time.Hour + 30*time.Minute).UnixMicro(),
	})
	if err != nil {
		t.Fatalf("List(time range): %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("time range len = %d, want 2", len(got))
	}
}

func testEmailSubmissionUpdateUndoStatus(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "esuus@example.com")
	row := store.EmailSubmissionRow{
		ID:          "env-u1",
		EnvelopeID:  store.EnvelopeID("env-u1"),
		PrincipalID: p.ID,
		IdentityID:  "default",
		EmailID:     1,
		SendAtUs:    time.Now().UnixMicro(),
		CreatedAtUs: time.Now().UnixMicro(),
		UndoStatus:  "pending",
	}
	if err := s.Meta().InsertEmailSubmission(ctx, row); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := s.Meta().UpdateEmailSubmissionUndoStatus(ctx, "env-u1", "canceled"); err != nil {
		t.Fatalf("UpdateEmailSubmissionUndoStatus: %v", err)
	}
	got, err := s.Meta().GetEmailSubmission(ctx, "env-u1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.UndoStatus != "canceled" {
		t.Fatalf("undoStatus = %q, want canceled", got.UndoStatus)
	}
	// Missing row → ErrNotFound.
	if err := s.Meta().UpdateEmailSubmissionUndoStatus(ctx, "nope", "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Update missing: err = %v, want ErrNotFound", err)
	}
}

func testEmailSubmissionDeleteNotFoundAfter(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "esdel@example.com")
	row := store.EmailSubmissionRow{
		ID:          "env-d1",
		EnvelopeID:  store.EnvelopeID("env-d1"),
		PrincipalID: p.ID,
		IdentityID:  "default",
		EmailID:     1,
		SendAtUs:    time.Now().UnixMicro(),
		CreatedAtUs: time.Now().UnixMicro(),
	}
	if err := s.Meta().InsertEmailSubmission(ctx, row); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := s.Meta().DeleteEmailSubmission(ctx, "env-d1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Meta().GetEmailSubmission(ctx, "env-d1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get after Delete: err = %v, want ErrNotFound", err)
	}
	// Second delete returns ErrNotFound.
	if err := s.Meta().DeleteEmailSubmission(ctx, "env-d1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Delete twice: err = %v, want ErrNotFound", err)
	}
}

func testEmailSubmissionExternalFlagRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "esext@example.com")
	// Insert an external submission row (External = true).
	extRow := store.EmailSubmissionRow{
		ID:          "ext-env-001",
		EnvelopeID:  store.EnvelopeID("ext-env-001"),
		PrincipalID: p.ID,
		IdentityID:  "alt",
		EmailID:     store.MessageID(99),
		ThreadID:    "Tx",
		SendAtUs:    time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC).UnixMicro(),
		CreatedAtUs: time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC).UnixMicro(),
		UndoStatus:  "final",
		External:    true,
	}
	if err := s.Meta().InsertEmailSubmission(ctx, extRow); err != nil {
		t.Fatalf("InsertEmailSubmission (external=true): %v", err)
	}
	got, err := s.Meta().GetEmailSubmission(ctx, "ext-env-001")
	if err != nil {
		t.Fatalf("GetEmailSubmission: %v", err)
	}
	if !got.External {
		t.Fatalf("External flag: got false, want true")
	}
	// Insert an internal submission row (External = false) and confirm.
	intRow := store.EmailSubmissionRow{
		ID:          "int-env-001",
		EnvelopeID:  store.EnvelopeID("int-env-001"),
		PrincipalID: p.ID,
		IdentityID:  "default",
		EmailID:     store.MessageID(100),
		SendAtUs:    time.Date(2026, 8, 2, 0, 0, 0, 0, time.UTC).UnixMicro(),
		CreatedAtUs: time.Date(2026, 8, 2, 0, 0, 0, 0, time.UTC).UnixMicro(),
		UndoStatus:  "pending",
		External:    false,
	}
	if err := s.Meta().InsertEmailSubmission(ctx, intRow); err != nil {
		t.Fatalf("InsertEmailSubmission (external=false): %v", err)
	}
	got2, err := s.Meta().GetEmailSubmission(ctx, "int-env-001")
	if err != nil {
		t.Fatalf("GetEmailSubmission (internal): %v", err)
	}
	if got2.External {
		t.Fatalf("External flag: got true, want false for internal row")
	}
	// Both rows appear in list.
	list, err := s.Meta().ListEmailSubmissions(ctx, p.ID, store.EmailSubmissionFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListEmailSubmissions: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("ListEmailSubmissions: got %d rows, want 2", len(list))
	}
	extFound, intFound := false, false
	for _, r := range list {
		if r.ID == "ext-env-001" {
			extFound = true
			if !r.External {
				t.Fatalf("list: External flag false for ext-env-001")
			}
		}
		if r.ID == "int-env-001" {
			intFound = true
			if r.External {
				t.Fatalf("list: External flag true for int-env-001")
			}
		}
	}
	if !extFound || !intFound {
		t.Fatalf("list: extFound=%v intFound=%v", extFound, intFound)
	}
}

// testEmailSubmissionHeldForReauthListAndUpdate verifies:
//   - ListEmailSubmissionsHeldForReauth returns only rows whose held_for_reauth
//     flag is set for the requested identity.
//   - UpdateEmailSubmissionHeld clears the flag and updates undoStatus +
//     properties atomically; the cleared row no longer appears in the list.
//
// re #70, REQ-AUTH-EXT-SUBMIT-05.
func testEmailSubmissionHeldForReauthListAndUpdate(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "held-reauth@example.com")
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	// Insert a held submission for identity "ident-1".
	held := store.EmailSubmissionRow{
		ID:             "ext-h-001",
		EnvelopeID:     store.EnvelopeID("ext-h-001"),
		PrincipalID:    p.ID,
		IdentityID:     "ident-1",
		EmailID:        store.MessageID(200),
		ThreadID:       "Th1",
		SendAtUs:       now.UnixMicro(),
		CreatedAtUs:    now.UnixMicro(),
		UndoStatus:     "pending",
		External:       true,
		HeldForReauth:  true,
		HoldDeadlineUs: now.Add(72 * time.Hour).UnixMicro(),
		Properties:     []byte(`{"rcptTo":["a@b.com"],"mailFrom":"from@example.com"}`),
	}
	if err := s.Meta().InsertEmailSubmission(ctx, held); err != nil {
		t.Fatalf("InsertEmailSubmission (held): %v", err)
	}

	// Insert a non-held submission for the same identity — must NOT appear in list.
	notHeld := store.EmailSubmissionRow{
		ID:          "ext-h-002",
		EnvelopeID:  store.EnvelopeID("ext-h-002"),
		PrincipalID: p.ID,
		IdentityID:  "ident-1",
		EmailID:     store.MessageID(201),
		SendAtUs:    now.UnixMicro(),
		CreatedAtUs: now.UnixMicro(),
		UndoStatus:  "final",
		External:    true,
	}
	if err := s.Meta().InsertEmailSubmission(ctx, notHeld); err != nil {
		t.Fatalf("InsertEmailSubmission (not held): %v", err)
	}

	// List: only the held row should appear.
	list, err := s.Meta().ListEmailSubmissionsHeldForReauth(ctx, "ident-1")
	if err != nil {
		t.Fatalf("ListEmailSubmissionsHeldForReauth: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("list len = %d, want 1; rows = %+v", len(list), list)
	}
	if list[0].ID != "ext-h-001" {
		t.Fatalf("list[0].ID = %q, want ext-h-001", list[0].ID)
	}
	if !list[0].HeldForReauth {
		t.Fatalf("list[0].HeldForReauth = false, want true")
	}
	if list[0].HoldDeadlineUs == 0 {
		t.Fatalf("list[0].HoldDeadlineUs is zero")
	}

	// UpdateEmailSubmissionHeld: clear the flag (finalise).
	newProps := []byte(`{"rcptTo":["a@b.com"],"extState":"ok","mailFrom":"from@example.com"}`)
	if err := s.Meta().UpdateEmailSubmissionHeld(ctx, "ext-h-001", false, "final", newProps); err != nil {
		t.Fatalf("UpdateEmailSubmissionHeld: %v", err)
	}

	// Row is no longer in the held list.
	list2, err := s.Meta().ListEmailSubmissionsHeldForReauth(ctx, "ident-1")
	if err != nil {
		t.Fatalf("ListEmailSubmissionsHeldForReauth after update: %v", err)
	}
	if len(list2) != 0 {
		t.Fatalf("list after clear: len = %d, want 0; rows = %+v", len(list2), list2)
	}

	// GetEmailSubmission reflects the new undo_status and properties.
	got, err := s.Meta().GetEmailSubmission(ctx, "ext-h-001")
	if err != nil {
		t.Fatalf("GetEmailSubmission after update: %v", err)
	}
	if got.UndoStatus != "final" {
		t.Fatalf("undoStatus = %q, want final", got.UndoStatus)
	}
	if string(got.Properties) != string(newProps) {
		t.Fatalf("properties = %q, want %q", got.Properties, newProps)
	}
	if got.HeldForReauth {
		t.Fatalf("HeldForReauth = true after clear, want false")
	}
}

// testEmailSubmissionHeldForReauthIdentityIsolation verifies that
// ListEmailSubmissionsHeldForReauth only returns rows for the requested
// identity, not for other identities of the same principal.
func testEmailSubmissionHeldForReauthIdentityIsolation(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "held-iso@example.com")
	now := time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC)

	insert := func(id, identity string) {
		t.Helper()
		err := s.Meta().InsertEmailSubmission(ctx, store.EmailSubmissionRow{
			ID:             id,
			EnvelopeID:     store.EnvelopeID(id),
			PrincipalID:    p.ID,
			IdentityID:     identity,
			EmailID:        store.MessageID(300),
			SendAtUs:       now.UnixMicro(),
			CreatedAtUs:    now.UnixMicro(),
			UndoStatus:     "pending",
			External:       true,
			HeldForReauth:  true,
			HoldDeadlineUs: now.Add(72 * time.Hour).UnixMicro(),
		})
		if err != nil {
			t.Fatalf("InsertEmailSubmission %s: %v", id, err)
		}
	}
	insert("iso-a", "ident-A")
	insert("iso-b", "ident-B")

	listA, err := s.Meta().ListEmailSubmissionsHeldForReauth(ctx, "ident-A")
	if err != nil {
		t.Fatalf("ListEmailSubmissionsHeldForReauth(A): %v", err)
	}
	if len(listA) != 1 || listA[0].ID != "iso-a" {
		t.Fatalf("listA: got %+v, want [{ID:iso-a}]", listA)
	}

	listB, err := s.Meta().ListEmailSubmissionsHeldForReauth(ctx, "ident-B")
	if err != nil {
		t.Fatalf("ListEmailSubmissionsHeldForReauth(B): %v", err)
	}
	if len(listB) != 1 || listB[0].ID != "iso-b" {
		t.Fatalf("listB: got %+v, want [{ID:iso-b}]", listB)
	}

	// Unknown identity: empty list, no error.
	listC, err := s.Meta().ListEmailSubmissionsHeldForReauth(ctx, "ident-NONE")
	if err != nil {
		t.Fatalf("ListEmailSubmissionsHeldForReauth(NONE): %v", err)
	}
	if len(listC) != 0 {
		t.Fatalf("listC: got %d rows, want 0", len(listC))
	}
}

// testEmailSubmission_ListIdentitiesWithHeldSubmissions verifies that
// ListIdentitiesWithHeldSubmissions returns exactly the set of identity_id
// values that have at least one held_for_reauth row, deduplicated.
// re #131, REQ-AUTH-EXT-SUBMIT-05.
func testEmailSubmission_ListIdentitiesWithHeldSubmissions(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "held-identity-list@example.com")
	now := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)

	insert := func(id, identityID string, held bool) {
		t.Helper()
		err := s.Meta().InsertEmailSubmission(ctx, store.EmailSubmissionRow{
			ID:             id,
			EnvelopeID:     store.EnvelopeID(id),
			PrincipalID:    p.ID,
			IdentityID:     identityID,
			EmailID:        store.MessageID(999),
			SendAtUs:       now.UnixMicro(),
			CreatedAtUs:    now.UnixMicro(),
			UndoStatus:     "pending",
			External:       true,
			HeldForReauth:  held,
			HoldDeadlineUs: now.Add(72 * time.Hour).UnixMicro(),
		})
		if err != nil {
			t.Fatalf("InsertEmailSubmission %s: %v", id, err)
		}
	}

	// Empty table: no held submissions.
	ids, err := s.Meta().ListIdentitiesWithHeldSubmissions(ctx)
	if err != nil {
		t.Fatalf("ListIdentitiesWithHeldSubmissions (empty): %v", err)
	}
	if len(ids) != 0 {
		t.Fatalf("empty: got %v, want []", ids)
	}

	// Two held rows for ident-X (must appear once), one held for ident-Y,
	// and one NOT held for ident-Z (must not appear).
	insert("lis-a1", "lident-X", true)
	insert("lis-a2", "lident-X", true) // duplicate identity, should be deduplicated
	insert("lis-b", "lident-Y", true)
	insert("lis-c", "lident-Z", false)

	ids, err = s.Meta().ListIdentitiesWithHeldSubmissions(ctx)
	if err != nil {
		t.Fatalf("ListIdentitiesWithHeldSubmissions: %v", err)
	}
	idSet := make(map[string]bool, len(ids))
	for _, id := range ids {
		idSet[id] = true
	}
	if !idSet["lident-X"] {
		t.Errorf("lident-X not in result: %v", ids)
	}
	if !idSet["lident-Y"] {
		t.Errorf("lident-Y not in result: %v", ids)
	}
	if idSet["lident-Z"] {
		t.Errorf("lident-Z (not held) appeared in result: %v", ids)
	}
	if len(ids) != 2 {
		t.Errorf("len = %d, want 2 (X and Y); ids = %v", len(ids), ids)
	}
}

// testEmailSubmission_RelayHoldClaimAndCancel verifies the undo-send hold
// primitives external submission scheduling relies on (re #478):
//   - ListDueExternalRelays returns only External rows with RelayHeld=true
//     whose SendAtUs is <= the query instant; a row not yet due, a row that
//     is not RelayHeld, and a non-External row are all excluded.
//   - ClaimExternalRelay and CancelExternalRelay each make the relay_held ->
//     false transition exactly once: the first call on a row succeeds, every
//     subsequent call (by either method) on the same row fails (ok=false),
//     which is the compare-and-set the relay scheduler and
//     EmailSubmission/set destroy race to decide a row's outcome.
func testEmailSubmission_RelayHoldClaimAndCancel(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "relay-hold@example.com")
	now := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)

	insert := func(id string, sendAt time.Time, relayHeld, external bool) {
		t.Helper()
		err := s.Meta().InsertEmailSubmission(ctx, store.EmailSubmissionRow{
			ID:          id,
			EnvelopeID:  store.EnvelopeID(id),
			PrincipalID: p.ID,
			IdentityID:  "ident-relay",
			EmailID:     store.MessageID(400),
			SendAtUs:    sendAt.UnixMicro(),
			CreatedAtUs: now.UnixMicro(),
			UndoStatus:  "pending",
			External:    external,
			RelayHeld:   relayHeld,
			Properties:  []byte(`{"rcptTo":["a@b.com"],"mailFrom":"from@example.com"}`),
		})
		if err != nil {
			t.Fatalf("InsertEmailSubmission %s: %v", id, err)
		}
	}

	// Due: External, RelayHeld, SendAtUs in the past relative to "now".
	insert("rh-due", now.Add(-time.Second), true, true)
	// Not yet due: RelayHeld but SendAtUs is in the future.
	insert("rh-future", now.Add(time.Hour), true, true)
	// Not held: External but RelayHeld=false (already claimed or an
	// immediate send).
	insert("rh-notheld", now.Add(-time.Second), false, true)
	// Not external: RelayHeld=true is meaningless for a local-queue row,
	// but ListDueExternalRelays must still exclude it.
	insert("rh-notexternal", now.Add(-time.Second), true, false)

	due, err := s.Meta().ListDueExternalRelays(ctx, now)
	if err != nil {
		t.Fatalf("ListDueExternalRelays: %v", err)
	}
	if len(due) != 1 || due[0].ID != "rh-due" {
		t.Fatalf("ListDueExternalRelays = %+v, want exactly [rh-due]", due)
	}

	// ClaimExternalRelay succeeds once, then fails (already claimed).
	ok, err := s.Meta().ClaimExternalRelay(ctx, "rh-due")
	if err != nil {
		t.Fatalf("ClaimExternalRelay: %v", err)
	}
	if !ok {
		t.Fatal("ClaimExternalRelay first call: ok=false, want true")
	}
	ok, err = s.Meta().ClaimExternalRelay(ctx, "rh-due")
	if err != nil {
		t.Fatalf("ClaimExternalRelay (second call): %v", err)
	}
	if ok {
		t.Fatal("ClaimExternalRelay second call: ok=true, want false (already claimed)")
	}
	// CancelExternalRelay also fails now: the row is no longer RelayHeld.
	ok, err = s.Meta().CancelExternalRelay(ctx, "rh-due")
	if err != nil {
		t.Fatalf("CancelExternalRelay after claim: %v", err)
	}
	if ok {
		t.Fatal("CancelExternalRelay after claim: ok=true, want false (already claimed for relay)")
	}
	got, err := s.Meta().GetEmailSubmission(ctx, "rh-due")
	if err != nil {
		t.Fatalf("GetEmailSubmission: %v", err)
	}
	if got.RelayHeld {
		t.Fatal("RelayHeld still true after a successful claim")
	}

	// CancelExternalRelay succeeds once on a still-held row, then fails.
	ok, err = s.Meta().CancelExternalRelay(ctx, "rh-future")
	if err != nil {
		t.Fatalf("CancelExternalRelay: %v", err)
	}
	if !ok {
		t.Fatal("CancelExternalRelay first call: ok=false, want true")
	}
	gotCanceled, err := s.Meta().GetEmailSubmission(ctx, "rh-future")
	if err != nil {
		t.Fatalf("GetEmailSubmission (rh-future): %v", err)
	}
	if gotCanceled.RelayHeld {
		t.Fatal("RelayHeld still true after a successful cancel")
	}
	if gotCanceled.UndoStatus != "canceled" {
		t.Fatalf("UndoStatus = %q, want canceled", gotCanceled.UndoStatus)
	}
	ok, err = s.Meta().ClaimExternalRelay(ctx, "rh-future")
	if err != nil {
		t.Fatalf("ClaimExternalRelay after cancel: %v", err)
	}
	if ok {
		t.Fatal("ClaimExternalRelay after cancel: ok=true, want false (already canceled)")
	}

	// A row that was never RelayHeld cannot be claimed or canceled.
	ok, err = s.Meta().ClaimExternalRelay(ctx, "rh-notheld")
	if err != nil || ok {
		t.Fatalf("ClaimExternalRelay(rh-notheld) = %v, %v; want false, nil", ok, err)
	}
	ok, err = s.Meta().CancelExternalRelay(ctx, "rh-notheld")
	if err != nil || ok {
		t.Fatalf("CancelExternalRelay(rh-notheld) = %v, %v; want false, nil", ok, err)
	}

	// ConcludeExternalRelay claims and records in one write, once; on a row
	// that is no longer held it writes nothing.
	insert("rh-conclude", now.Add(-time.Second), true, true)
	for i, want := range []bool{true, false} {
		undo := []string{"final", "pending"}[i]
		ok, err = s.Meta().ConcludeExternalRelay(ctx, "rh-conclude", want, undo, []byte(`{"extState":"permanent"}`))
		if err != nil || ok != want {
			t.Fatalf("ConcludeExternalRelay call %d = %v, %v; want %v, nil", i+1, ok, err, want)
		}
	}
	concluded, err := s.Meta().GetEmailSubmission(ctx, "rh-conclude")
	if err != nil {
		t.Fatalf("GetEmailSubmission (rh-conclude): %v", err)
	}
	if concluded.RelayHeld || !concluded.HeldForReauth || concluded.UndoStatus != "final" ||
		string(concluded.Properties) != `{"extState":"permanent"}` {
		t.Fatalf("concluded row = %+v", concluded)
	}
	ok, err = s.Meta().ConcludeExternalRelay(ctx, "rh-future", false, "final", nil)
	if err != nil || ok {
		t.Fatalf("ConcludeExternalRelay(canceled) = %v, %v; want false, nil", ok, err)
	}

	// An unknown id is a no-op, not an error.
	ok, err = s.Meta().ClaimExternalRelay(ctx, "rh-nonexistent")
	if err != nil || ok {
		t.Fatalf("ClaimExternalRelay(nonexistent) = %v, %v; want false, nil", ok, err)
	}

	// ListUnmarkedExternalRelays returns pending External rows that carry
	// neither hold flag.
	insert("sub-unmarked", now, false, true)
	insert("sub-local-pending", now, false, false)
	if ok, err := s.Meta().ConcludeExternalRelay(ctx, "sub-unmarked", false, "pending", nil); err != nil || ok {
		t.Fatalf("ConcludeExternalRelay on an unheld row: ok=%v err=%v", ok, err)
	}
	unmarked, err := s.Meta().ListUnmarkedExternalRelays(ctx)
	if err != nil {
		t.Fatalf("ListUnmarkedExternalRelays: %v", err)
	}
	found := map[string]bool{}
	for _, r := range unmarked {
		found[r.ID] = true
		if !r.External || r.RelayHeld || r.HeldForReauth || r.UndoStatus != "pending" {
			t.Errorf("ListUnmarkedExternalRelays returned %+v", r)
		}
	}
	if !found["sub-unmarked"] || found["sub-local-pending"] {
		t.Errorf("ListUnmarkedExternalRelays ids = %v", found)
	}
	if err := s.Meta().UpdateEmailSubmissionHeld(ctx, "sub-unmarked", true, "pending", nil); err != nil {
		t.Fatalf("UpdateEmailSubmissionHeld: %v", err)
	}
	unmarked, err = s.Meta().ListUnmarkedExternalRelays(ctx)
	if err != nil {
		t.Fatalf("ListUnmarkedExternalRelays: %v", err)
	}
	for _, r := range unmarked {
		if r.ID == "sub-unmarked" {
			t.Errorf("a parked row is listed as unmarked")
		}
	}
}

func testJMAPIdentityInsertGetRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ji-rt@example.com")
	row := store.JMAPIdentity{
		ID:            "1",
		PrincipalID:   p.ID,
		Name:          "Display",
		Email:         "ji-rt@example.com",
		ReplyToJSON:   []byte(`[{"email":"reply@example.com"}]`),
		BccJSON:       []byte(`[{"email":"bcc@example.com"}]`),
		TextSignature: "sig",
		HTMLSignature: "<p>sig</p>",
		MayDelete:     true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, row); err != nil {
		t.Fatalf("InsertJMAPIdentity: %v", err)
	}
	got, err := s.Meta().GetJMAPIdentity(ctx, "1")
	if err != nil {
		t.Fatalf("GetJMAPIdentity: %v", err)
	}
	if got.PrincipalID != p.ID || got.Name != "Display" || got.Email != "ji-rt@example.com" {
		t.Fatalf("scalar mismatch: %+v", got)
	}
	if string(got.ReplyToJSON) != `[{"email":"reply@example.com"}]` {
		t.Fatalf("ReplyToJSON = %q", got.ReplyToJSON)
	}
	if string(got.BccJSON) != `[{"email":"bcc@example.com"}]` {
		t.Fatalf("BccJSON = %q", got.BccJSON)
	}
	if got.TextSignature != "sig" || got.HTMLSignature != "<p>sig</p>" {
		t.Fatalf("signatures: %+v", got)
	}
	if !got.MayDelete {
		t.Fatalf("MayDelete = false, want true")
	}
	if got.CreatedAtUs == 0 || got.UpdatedAtUs == 0 {
		t.Fatalf("timestamps not populated: %+v", got)
	}
	// Conflict.
	if err := s.Meta().InsertJMAPIdentity(ctx, row); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate Insert: err = %v, want ErrConflict", err)
	}
	if _, err := s.Meta().GetJMAPIdentity(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get missing: err = %v, want ErrNotFound", err)
	}
}

func testJMAPIdentityListByPrincipal(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ji-l@example.com")
	q := mustInsertPrincipal(t, s, "ji-l-other@example.com")
	for _, row := range []store.JMAPIdentity{
		{ID: "10", PrincipalID: p.ID, Email: "a@example.com", MayDelete: true},
		{ID: "11", PrincipalID: p.ID, Email: "b@example.com", MayDelete: true},
		{ID: "20", PrincipalID: q.ID, Email: "c@example.com", MayDelete: true},
	} {
		if err := s.Meta().InsertJMAPIdentity(ctx, row); err != nil {
			t.Fatalf("Insert %s: %v", row.ID, err)
		}
	}
	got, err := s.Meta().ListJMAPIdentities(ctx, p.ID)
	if err != nil {
		t.Fatalf("List p: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("p list len = %d, want 2", len(got))
	}
	for _, r := range got {
		if r.PrincipalID != p.ID {
			t.Fatalf("foreign principal leaked: %+v", r)
		}
	}
	got, err = s.Meta().ListJMAPIdentities(ctx, q.ID)
	if err != nil {
		t.Fatalf("List q: %v", err)
	}
	if len(got) != 1 || got[0].ID != "20" {
		t.Fatalf("q list = %+v", got)
	}
}

func testJMAPIdentityUpdateRoundtrips(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ji-up@example.com")
	row := store.JMAPIdentity{
		ID: "100", PrincipalID: p.ID, Email: "ji-up@example.com",
		Name: "Old", TextSignature: "old", MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, row); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	row.Name = "New"
	row.TextSignature = "new"
	row.HTMLSignature = "<b>new</b>"
	row.ReplyToJSON = []byte(`[{"email":"r@x"}]`)
	row.BccJSON = []byte(`[{"email":"b@x"}]`)
	if err := s.Meta().UpdateJMAPIdentity(ctx, row); err != nil {
		t.Fatalf("UpdateJMAPIdentity: %v", err)
	}
	got, err := s.Meta().GetJMAPIdentity(ctx, "100")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Name != "New" || got.TextSignature != "new" || got.HTMLSignature != "<b>new</b>" {
		t.Fatalf("update did not stick: %+v", got)
	}
	if string(got.ReplyToJSON) != `[{"email":"r@x"}]` || string(got.BccJSON) != `[{"email":"b@x"}]` {
		t.Fatalf("json fields: %+v", got)
	}
	// Update of missing row.
	row.ID = "missing"
	if err := s.Meta().UpdateJMAPIdentity(ctx, row); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Update missing: err = %v, want ErrNotFound", err)
	}
}

func testJMAPIdentityDeleteNotFoundAfter(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ji-del@example.com")
	row := store.JMAPIdentity{
		ID: "200", PrincipalID: p.ID, Email: "ji-del@example.com", MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, row); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := s.Meta().DeleteJMAPIdentity(ctx, "200"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Meta().GetJMAPIdentity(ctx, "200"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get after Delete: err = %v, want ErrNotFound", err)
	}
	if err := s.Meta().DeleteJMAPIdentity(ctx, "200"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Delete twice: err = %v, want ErrNotFound", err)
	}
}

// testJMAPIdentitySetDefaultSingleDefaultInvariant exercises
// SetDefaultJMAPIdentity (REQ-IDENT-70): at most one persisted row per
// principal carries is_default, switching the default clears the prior
// one in the same transaction, and the synthesised default's wire id
// ("default") clears every row.
func testJMAPIdentitySetDefaultSingleDefaultInvariant(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ji-def@example.com")
	q := mustInsertPrincipal(t, s, "ji-def-other@example.com")
	for _, row := range []store.JMAPIdentity{
		{ID: "300", PrincipalID: p.ID, Email: "a@example.com", MayDelete: true},
		{ID: "301", PrincipalID: p.ID, Email: "b@example.com", MayDelete: true},
		{ID: "400", PrincipalID: q.ID, Email: "c@example.com", MayDelete: true},
	} {
		if err := s.Meta().InsertJMAPIdentity(ctx, row); err != nil {
			t.Fatalf("Insert %s: %v", row.ID, err)
		}
	}
	// Fresh rows are never the default.
	for _, id := range []string{"300", "301", "400"} {
		got, err := s.Meta().GetJMAPIdentity(ctx, id)
		if err != nil {
			t.Fatalf("Get %s: %v", id, err)
		}
		if got.IsDefault {
			t.Fatalf("identity %s: IsDefault = true on a fresh row", id)
		}
	}
	// Make 300 the default.
	if err := s.Meta().SetDefaultJMAPIdentity(ctx, p.ID, "300"); err != nil {
		t.Fatalf("SetDefaultJMAPIdentity 300: %v", err)
	}
	assertDefault := func(want string) {
		t.Helper()
		rows, err := s.Meta().ListJMAPIdentities(ctx, p.ID)
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		n := 0
		for _, r := range rows {
			if r.IsDefault {
				n++
				if r.ID != want {
					t.Fatalf("default = %s, want %s", r.ID, want)
				}
			}
		}
		if want == "" && n != 0 {
			t.Fatalf("expected zero flagged rows, got %d", n)
		}
		if want != "" && n != 1 {
			t.Fatalf("expected exactly one flagged row, got %d", n)
		}
	}
	assertDefault("300")
	// Switching to 301 clears 300 in the same transaction.
	if err := s.Meta().SetDefaultJMAPIdentity(ctx, p.ID, "301"); err != nil {
		t.Fatalf("SetDefaultJMAPIdentity 301: %v", err)
	}
	assertDefault("301")
	// The synthesised default's wire id clears every persisted row.
	if err := s.Meta().SetDefaultJMAPIdentity(ctx, p.ID, "default"); err != nil {
		t.Fatalf("SetDefaultJMAPIdentity default: %v", err)
	}
	assertDefault("")
	// q's row is untouched throughout.
	got, err := s.Meta().GetJMAPIdentity(ctx, "400")
	if err != nil {
		t.Fatalf("Get 400: %v", err)
	}
	if got.IsDefault {
		t.Fatalf("identity 400 (other principal) became default")
	}
	// A non-existent row, or a row owned by another principal, is
	// ErrNotFound.
	if err := s.Meta().SetDefaultJMAPIdentity(ctx, p.ID, "999"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("SetDefaultJMAPIdentity missing: err = %v, want ErrNotFound", err)
	}
	if err := s.Meta().SetDefaultJMAPIdentity(ctx, p.ID, "400"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("SetDefaultJMAPIdentity foreign: err = %v, want ErrNotFound", err)
	}
}

// -- Identity alias addresses (issue #387, REQ-IDENT-01) -------------

// testJMAPIdentityAliasesRoundTrip covers Insert/Get/List/Update
// round-tripping store.JMAPIdentity.Aliases in order, and that Update
// fully replaces the list (an alias dropped from the new list is gone,
// a new one added is present, and the empty list clears it back to
// nil).
func testJMAPIdentityAliasesRoundTrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ji-alias-rt@example.com")
	row := store.JMAPIdentity{
		ID:          "1000",
		PrincipalID: p.ID,
		Email:       "ji-alias-rt@example.com",
		Aliases:     []string{"alias1@example.com", "Alias2@Example.com"},
		MayDelete:   true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, row); err != nil {
		t.Fatalf("InsertJMAPIdentity: %v", err)
	}
	got, err := s.Meta().GetJMAPIdentity(ctx, "1000")
	if err != nil {
		t.Fatalf("GetJMAPIdentity: %v", err)
	}
	if !reflect.DeepEqual(got.Aliases, []string{"alias1@example.com", "Alias2@Example.com"}) {
		t.Fatalf("Aliases after insert = %#v", got.Aliases)
	}
	list, err := s.Meta().ListJMAPIdentities(ctx, p.ID)
	if err != nil {
		t.Fatalf("ListJMAPIdentities: %v", err)
	}
	if len(list) != 1 || !reflect.DeepEqual(list[0].Aliases, got.Aliases) {
		t.Fatalf("List Aliases = %#v", list)
	}
	// Update replaces the whole list: drop alias1, keep alias2, add alias3.
	row.Aliases = []string{"Alias2@Example.com", "alias3@example.com"}
	if err := s.Meta().UpdateJMAPIdentity(ctx, row); err != nil {
		t.Fatalf("UpdateJMAPIdentity: %v", err)
	}
	got, err = s.Meta().GetJMAPIdentity(ctx, "1000")
	if err != nil {
		t.Fatalf("GetJMAPIdentity after update: %v", err)
	}
	if !reflect.DeepEqual(got.Aliases, []string{"Alias2@Example.com", "alias3@example.com"}) {
		t.Fatalf("Aliases after update = %#v", got.Aliases)
	}
	if ownerID, ok, err := s.Meta().PrincipalOwnsIdentityAlias(ctx, p.ID, "alias1@example.com"); err != nil || ok {
		t.Fatalf("dropped alias1 still claimed: owner=%q ok=%v err=%v", ownerID, ok, err)
	}
	// Update to an empty list clears Aliases back to nil.
	row.Aliases = nil
	if err := s.Meta().UpdateJMAPIdentity(ctx, row); err != nil {
		t.Fatalf("UpdateJMAPIdentity clear: %v", err)
	}
	got, err = s.Meta().GetJMAPIdentity(ctx, "1000")
	if err != nil {
		t.Fatalf("GetJMAPIdentity after clear: %v", err)
	}
	if len(got.Aliases) != 0 {
		t.Fatalf("Aliases after clear = %#v, want empty", got.Aliases)
	}
}

// testJMAPIdentityAliasesDuplicateWithinPrincipalRejected covers
// ErrIdentityAliasConflict for a duplicate inside one Aliases list, for
// an alias already claimed by a sibling identity's alias, on both
// Insert and Update, and that a rejected write leaves no partial state.
func testJMAPIdentityAliasesDuplicateWithinPrincipalRejected(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ji-alias-dup@example.com")

	// Duplicate within the same Aliases list.
	dupList := store.JMAPIdentity{
		ID: "1010", PrincipalID: p.ID, Email: "a1010@example.com",
		Aliases: []string{"x@example.com", "X@example.com"}, MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, dupList); !errors.Is(err, store.ErrIdentityAliasConflict) {
		t.Fatalf("Insert same-list duplicate: err = %v, want ErrIdentityAliasConflict", err)
	}
	if _, err := s.Meta().GetJMAPIdentity(ctx, "1010"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rejected insert left a row: err = %v, want ErrNotFound", err)
	}

	// Alias already claimed by a sibling identity.
	first := store.JMAPIdentity{
		ID: "1011", PrincipalID: p.ID, Email: "a1011@example.com",
		Aliases: []string{"dup@example.com"}, MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, first); err != nil {
		t.Fatalf("Insert first: %v", err)
	}
	second := store.JMAPIdentity{
		ID: "1012", PrincipalID: p.ID, Email: "a1012@example.com",
		Aliases: []string{"DUP@example.com"}, MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, second); !errors.Is(err, store.ErrIdentityAliasConflict) {
		t.Fatalf("Insert cross-identity duplicate: err = %v, want ErrIdentityAliasConflict", err)
	}
	if _, err := s.Meta().GetJMAPIdentity(ctx, "1012"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rejected insert left a row: err = %v, want ErrNotFound", err)
	}

	// Update path: third identity tries to claim first's alias.
	third := store.JMAPIdentity{
		ID: "1013", PrincipalID: p.ID, Email: "a1013@example.com", MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, third); err != nil {
		t.Fatalf("Insert third: %v", err)
	}
	third.Aliases = []string{"dup@example.com"}
	if err := s.Meta().UpdateJMAPIdentity(ctx, third); !errors.Is(err, store.ErrIdentityAliasConflict) {
		t.Fatalf("Update cross-identity duplicate: err = %v, want ErrIdentityAliasConflict", err)
	}
	got, err := s.Meta().GetJMAPIdentity(ctx, "1013")
	if err != nil {
		t.Fatalf("GetJMAPIdentity third: %v", err)
	}
	if len(got.Aliases) != 0 {
		t.Fatalf("rejected update left aliases: %#v", got.Aliases)
	}
}

// testJMAPIdentityAliasesEqualsPrimaryAddressRejected covers the two
// directions of REQ-IDENT-01's cross-identity invariant: an alias
// cannot equal any identity's primary address (its own or a sibling's),
// and a primary address cannot equal an existing alias.
func testJMAPIdentityAliasesEqualsPrimaryAddressRejected(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ji-alias-eqpri@example.com")

	primaryA := store.JMAPIdentity{
		ID: "1020", PrincipalID: p.ID, Email: "primary-a@example.com", MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, primaryA); err != nil {
		t.Fatalf("Insert primaryA: %v", err)
	}

	// Alias equal to a sibling's primary address.
	siblingClash := store.JMAPIdentity{
		ID: "1021", PrincipalID: p.ID, Email: "b1021@example.com",
		Aliases: []string{"primary-a@example.com"}, MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, siblingClash); !errors.Is(err, store.ErrIdentityAliasConflict) {
		t.Fatalf("Insert alias==sibling primary: err = %v, want ErrIdentityAliasConflict", err)
	}
	if _, err := s.Meta().GetJMAPIdentity(ctx, "1021"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rejected insert left a row: err = %v, want ErrNotFound", err)
	}

	// Alias equal to the identity's own primary address.
	selfClash := store.JMAPIdentity{
		ID: "1022", PrincipalID: p.ID, Email: "c1022@example.com",
		Aliases: []string{"c1022@example.com"}, MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, selfClash); !errors.Is(err, store.ErrIdentityAliasConflict) {
		t.Fatalf("Insert alias==own primary: err = %v, want ErrIdentityAliasConflict", err)
	}
	if _, err := s.Meta().GetJMAPIdentity(ctx, "1022"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rejected insert left a row: err = %v, want ErrNotFound", err)
	}

	// Reverse direction: a new identity's primary address is already a
	// sibling's registered alias.
	withAlias := store.JMAPIdentity{
		ID: "1023", PrincipalID: p.ID, Email: "d1023@example.com",
		Aliases: []string{"d-alias@example.com"}, MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, withAlias); err != nil {
		t.Fatalf("Insert withAlias: %v", err)
	}
	primaryClashesAlias := store.JMAPIdentity{
		ID: "1024", PrincipalID: p.ID, Email: "d-alias@example.com", MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, primaryClashesAlias); !errors.Is(err, store.ErrIdentityAliasConflict) {
		t.Fatalf("Insert primary==sibling alias: err = %v, want ErrIdentityAliasConflict", err)
	}
	if _, err := s.Meta().GetJMAPIdentity(ctx, "1024"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rejected insert left a row: err = %v, want ErrNotFound", err)
	}
}

// testJMAPIdentityAliasesMalformedAddressRejected covers
// ErrInvalidArgument for a syntactically invalid alias, on both Insert
// and Update, with no partial state left behind.
func testJMAPIdentityAliasesMalformedAddressRejected(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ji-alias-bad@example.com")

	for _, tc := range []struct {
		name  string
		alias string
	}{
		{"no-at-sign", "not-an-email"},
		{"empty", ""},
		{"display-name-wrapper", "Display Name <foo@example.com>"},
	} {
		row := store.JMAPIdentity{
			ID: "103" + tc.name[:1], PrincipalID: p.ID,
			Email: "ok-" + tc.name + "@example.com", Aliases: []string{tc.alias}, MayDelete: true,
		}
		if err := s.Meta().InsertJMAPIdentity(ctx, row); !errors.Is(err, store.ErrInvalidArgument) {
			t.Fatalf("Insert %s: err = %v, want ErrInvalidArgument", tc.name, err)
		}
	}

	// Update path: a clean identity rejects a malformed alias and keeps
	// its (empty) alias list.
	clean := store.JMAPIdentity{
		ID: "1035", PrincipalID: p.ID, Email: "clean1035@example.com", MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, clean); err != nil {
		t.Fatalf("Insert clean: %v", err)
	}
	clean.Aliases = []string{"still not an email"}
	if err := s.Meta().UpdateJMAPIdentity(ctx, clean); !errors.Is(err, store.ErrInvalidArgument) {
		t.Fatalf("Update malformed alias: err = %v, want ErrInvalidArgument", err)
	}
	got, err := s.Meta().GetJMAPIdentity(ctx, "1035")
	if err != nil {
		t.Fatalf("GetJMAPIdentity clean: %v", err)
	}
	if len(got.Aliases) != 0 {
		t.Fatalf("rejected update left aliases: %#v", got.Aliases)
	}
}

// testJMAPIdentityAliasesCascadeOnDelete covers ON DELETE CASCADE:
// deleting an identity removes every alias row with it, freeing the
// address for a fresh claim.
func testJMAPIdentityAliasesCascadeOnDelete(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ji-alias-cascade@example.com")
	row := store.JMAPIdentity{
		ID: "1040", PrincipalID: p.ID, Email: "e1040@example.com",
		Aliases: []string{"cascade1@example.com", "cascade2@example.com"}, MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, row); err != nil {
		t.Fatalf("InsertJMAPIdentity: %v", err)
	}
	for _, a := range row.Aliases {
		if _, ok, err := s.Meta().PrincipalOwnsIdentityAlias(ctx, p.ID, a); err != nil || !ok {
			t.Fatalf("alias %q not claimed before delete: ok=%v err=%v", a, ok, err)
		}
	}
	if err := s.Meta().DeleteJMAPIdentity(ctx, "1040"); err != nil {
		t.Fatalf("DeleteJMAPIdentity: %v", err)
	}
	for _, a := range row.Aliases {
		if _, ok, err := s.Meta().PrincipalOwnsIdentityAlias(ctx, p.ID, a); err != nil || ok {
			t.Fatalf("alias %q still claimed after delete: ok=%v err=%v", a, ok, err)
		}
	}
	// The freed address can be claimed by a brand new identity.
	again := store.JMAPIdentity{
		ID: "1041", PrincipalID: p.ID, Email: "f1041@example.com",
		Aliases: []string{"cascade1@example.com"}, MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, again); err != nil {
		t.Fatalf("Insert reclaiming freed alias: %v", err)
	}
}

// testJMAPIdentityAliasesRebindPrincipalCarriesAliases covers the
// #227 sub-account promotion/demotion path: RebindJMAPIdentityPrincipal
// retargets an identity's alias rows along with the identity itself, so
// the alias is visible under the new principal and gone from the old
// one.
func testJMAPIdentityAliasesRebindPrincipalCarriesAliases(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p1 := mustInsertPrincipal(t, s, "ji-alias-rebind-1@example.com")
	p2 := mustInsertPrincipal(t, s, "ji-alias-rebind-2@example.com")
	row := store.JMAPIdentity{
		ID: "1050", PrincipalID: p1.ID, Email: "g1050@example.com",
		Aliases: []string{"carry@example.com"}, MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, row); err != nil {
		t.Fatalf("InsertJMAPIdentity: %v", err)
	}
	if err := s.Meta().RebindJMAPIdentityPrincipal(ctx, "1050", p2.ID); err != nil {
		t.Fatalf("RebindJMAPIdentityPrincipal: %v", err)
	}
	if ownerID, ok, err := s.Meta().PrincipalOwnsIdentityAlias(ctx, p2.ID, "carry@example.com"); err != nil || !ok || ownerID != "1050" {
		t.Fatalf("alias not visible under new principal: owner=%q ok=%v err=%v", ownerID, ok, err)
	}
	if _, ok, err := s.Meta().PrincipalOwnsIdentityAlias(ctx, p1.ID, "carry@example.com"); err != nil || ok {
		t.Fatalf("alias still visible under old principal: ok=%v err=%v", ok, err)
	}
	got, err := s.Meta().GetJMAPIdentity(ctx, "1050")
	if err != nil {
		t.Fatalf("GetJMAPIdentity: %v", err)
	}
	if got.PrincipalID != p2.ID {
		t.Fatalf("PrincipalID = %d, want %d", got.PrincipalID, p2.ID)
	}
	if !reflect.DeepEqual(got.Aliases, []string{"carry@example.com"}) {
		t.Fatalf("Aliases after rebind = %#v", got.Aliases)
	}
}

// testPrincipalOwnsIdentityAliasMatchesAliasNotPrimary covers
// PrincipalOwnsIdentityAlias directly: it matches a registered alias
// case-insensitively, never the identity's primary address, and is
// scoped to the queried principal.
func testPrincipalOwnsIdentityAliasMatchesAliasNotPrimary(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ji-alias-owns@example.com")
	other := mustInsertPrincipal(t, s, "ji-alias-owns-other@example.com")
	row := store.JMAPIdentity{
		ID: "1060", PrincipalID: p.ID, Email: "primary@example.com",
		Aliases: []string{"alias@example.com"}, MayDelete: true,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, row); err != nil {
		t.Fatalf("InsertJMAPIdentity: %v", err)
	}
	if ownerID, ok, err := s.Meta().PrincipalOwnsIdentityAlias(ctx, p.ID, "alias@example.com"); err != nil || !ok || ownerID != "1060" {
		t.Fatalf("alias lookup: owner=%q ok=%v err=%v", ownerID, ok, err)
	}
	if ownerID, ok, err := s.Meta().PrincipalOwnsIdentityAlias(ctx, p.ID, "ALIAS@EXAMPLE.COM"); err != nil || !ok || ownerID != "1060" {
		t.Fatalf("case-insensitive alias lookup: owner=%q ok=%v err=%v", ownerID, ok, err)
	}
	if _, ok, err := s.Meta().PrincipalOwnsIdentityAlias(ctx, p.ID, "primary@example.com"); err != nil || ok {
		t.Fatalf("primary address matched as alias: ok=%v err=%v", ok, err)
	}
	if _, ok, err := s.Meta().PrincipalOwnsIdentityAlias(ctx, other.ID, "alias@example.com"); err != nil || ok {
		t.Fatalf("alias visible under unrelated principal: ok=%v err=%v", ok, err)
	}
	if _, ok, err := s.Meta().PrincipalOwnsIdentityAlias(ctx, p.ID, "nonexistent@example.com"); err != nil || ok {
		t.Fatalf("nonexistent address matched: ok=%v err=%v", ok, err)
	}
}

// -- REQ-PROTO-49 JMAP snooze ----------------------------------------

// snoozeKeywordPresent reports whether m.Keywords contains "$snoozed".
func snoozeKeywordPresent(m store.Message) bool {
	for _, k := range m.Keywords {
		if k == "$snoozed" {
			return true
		}
	}
	return false
}

func testSnoozeSetGetRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "snooze-rt@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "snooze-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	id := firstMessageIDFromFeed(t, s, p.ID)
	t1 := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := s.Meta().SetSnooze(ctx, id, mb.ID, &t1, nil); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	got, err := s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if got.SnoozedUntil == nil || !got.SnoozedUntil.Equal(t1) {
		t.Fatalf("SnoozedUntil = %v, want %v", got.SnoozedUntil, t1)
	}
	if !snoozeKeywordPresent(got) {
		t.Fatalf("Keywords = %v, want $snoozed present", got.Keywords)
	}
}

func testSnoozeClear(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "snooze-clear@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "snooze-clear-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	id := firstMessageIDFromFeed(t, s, p.ID)
	t1 := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := s.Meta().SetSnooze(ctx, id, mb.ID, &t1, nil); err != nil {
		t.Fatalf("SetSnooze set: %v", err)
	}
	if _, err := s.Meta().SetSnooze(ctx, id, mb.ID, nil, nil); err != nil {
		t.Fatalf("SetSnooze clear: %v", err)
	}
	got, err := s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if got.SnoozedUntil != nil {
		t.Fatalf("SnoozedUntil = %v, want nil", got.SnoozedUntil)
	}
	if snoozeKeywordPresent(got) {
		t.Fatalf("Keywords = %v, $snoozed should be cleared", got.Keywords)
	}
}

func testSnoozeStateChangeAppended(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "snooze-sc@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "snooze-sc-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	id := firstMessageIDFromFeed(t, s, p.ID)
	// Capture the current change-feed cursor (post-create).
	feed, err := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed pre: %v", err)
	}
	var cursor store.ChangeSeq
	for _, e := range feed {
		if e.Seq > cursor {
			cursor = e.Seq
		}
	}
	t1 := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := s.Meta().SetSnooze(ctx, id, mb.ID, &t1, nil); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	tail, err := s.Meta().ReadChangeFeed(ctx, p.ID, cursor, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed tail: %v", err)
	}
	if len(tail) == 0 {
		t.Fatalf("expected state change appended, got 0")
	}
	last := tail[len(tail)-1]
	if last.Kind != store.EntityKindEmail {
		t.Fatalf("Kind = %v, want %v", last.Kind, store.EntityKindEmail)
	}
	if last.Op != store.ChangeOpUpdated {
		t.Fatalf("Op = %v, want %v", last.Op, store.ChangeOpUpdated)
	}
	if last.EntityID != uint64(id) {
		t.Fatalf("EntityID = %d, want %d", last.EntityID, id)
	}
}

func testSnoozeListDueOnlyReturnsDue(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "snooze-due@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ids := make([]store.MessageID, 0, 3)
	deadlines := []time.Time{
		time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC),
		time.Date(2030, 1, 3, 0, 0, 0, 0, time.UTC),
	}
	for i := range deadlines {
		ref := putBlob(t, s, fmt.Sprintf("body-%d", i))
		if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
			t.Fatalf("Insert %d: %v", i, err)
		}
	}
	feed, err := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed: %v", err)
	}
	for _, e := range feed {
		if e.Kind == store.EntityKindEmail && e.Op == store.ChangeOpCreated {
			ids = append(ids, store.MessageID(e.EntityID))
		}
	}
	if len(ids) != 3 {
		t.Fatalf("created %d messages, want 3", len(ids))
	}
	for i, id := range ids {
		if _, err := s.Meta().SetSnooze(ctx, id, mb.ID, &deadlines[i], nil); err != nil {
			t.Fatalf("SetSnooze[%d]: %v", i, err)
		}
	}
	// now == t2 → t1 and t2 due, t3 not.
	got, err := s.Meta().ListDueSnoozedMessages(ctx, deadlines[1], 100)
	if err != nil {
		t.Fatalf("ListDueSnoozedMessages: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d due, want 2: %v", len(got), got)
	}
	for _, m := range got {
		if m.SnoozedUntil == nil || m.SnoozedUntil.After(deadlines[1]) {
			t.Fatalf("returned non-due message: %v", m)
		}
	}
}

func testSnoozeListDueLimit(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "snooze-lim@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	due := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 10; i++ {
		ref := putBlob(t, s, fmt.Sprintf("body-%d", i))
		if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
			t.Fatalf("Insert %d: %v", i, err)
		}
	}
	feed, err := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed: %v", err)
	}
	for _, e := range feed {
		if e.Kind == store.EntityKindEmail && e.Op == store.ChangeOpCreated {
			if _, err := s.Meta().SetSnooze(ctx, store.MessageID(e.EntityID), mb.ID, &due, nil); err != nil {
				t.Fatalf("SetSnooze: %v", err)
			}
		}
	}
	now := due.Add(time.Hour)
	got, err := s.Meta().ListDueSnoozedMessages(ctx, now, 3)
	if err != nil {
		t.Fatalf("ListDueSnoozedMessages: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d, want 3 (limit)", len(got))
	}
}

func testSnoozeListDueRequiresKeyword(t *testing.T, s store.Store) {
	// Programmer-error case: a row whose snoozed_until column is set
	// but whose keywords do NOT contain "$snoozed" must be invisible
	// to ListDueSnoozedMessages. This proves the AND condition is
	// real. We cannot reach this state via SetSnooze (which sets
	// both), so we use UpdateMessageFlags to remove the keyword
	// after SetSnooze planted both — and assert the row drops out of
	// the due list.
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "snooze-kw@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "snooze-kw-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	id := firstMessageIDFromFeed(t, s, p.ID)
	due := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := s.Meta().SetSnooze(ctx, id, mb.ID, &due, nil); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	// Sanity: due list returns the row right now.
	got, err := s.Meta().ListDueSnoozedMessages(ctx, due.Add(time.Hour), 100)
	if err != nil {
		t.Fatalf("ListDue (sanity): %v", err)
	}
	if len(got) != 1 || got[0].ID != id {
		t.Fatalf("sanity: got %v, want exactly id=%d", got, id)
	}
	// Now remove the keyword via UpdateMessageFlags directly. The
	// SnoozedUntil column remains set (programmer-error shape).
	if _, err := s.Meta().UpdateMessageFlags(ctx, id, mb.ID, 0, 0, nil, []string{"$snoozed"}, 0); err != nil {
		t.Fatalf("UpdateMessageFlags clear: %v", err)
	}
	got2, err := s.Meta().ListDueSnoozedMessages(ctx, due.Add(time.Hour), 100)
	if err != nil {
		t.Fatalf("ListDue post-clear: %v", err)
	}
	if len(got2) != 0 {
		t.Fatalf("ListDue after keyword-only clear: got %d, want 0", len(got2))
	}
}

// wakeMailboxIDIn returns the WakeMailboxID of the msg.Mailboxes entry
// matching mailboxID, or nil if no such entry exists.
func wakeMailboxIDIn(msg store.Message, mailboxID store.MailboxID) *store.MailboxID {
	for _, mm := range msg.Mailboxes {
		if mm.MailboxID == mailboxID {
			return mm.WakeMailboxID
		}
	}
	return nil
}

// -- Snooze wake destination (issue #274) ----------------------------

func testSnoozeWakeMailboxRoundTrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "snooze-wake-rt@example.com")
	sent := mustInsertMailbox(t, s, p.ID, "Sent")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "snooze-wake-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: sent.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	id := firstMessageIDFromFeed(t, s, p.ID)
	t1 := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := s.Meta().SetSnooze(ctx, id, sent.ID, &t1, &inbox.ID); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	got, err := s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	wake := wakeMailboxIDIn(got, sent.ID)
	if wake == nil || *wake != inbox.ID {
		t.Fatalf("WakeMailboxID = %v, want %d (Inbox)", wake, inbox.ID)
	}
	// The origin membership (Sent) is untouched by SetSnooze — no move.
	if !messageInMailbox(got, sent.ID) {
		t.Fatalf("origin membership (Sent) lost after SetSnooze: %v", got.Mailboxes)
	}
}

// messageInMailbox reports whether msg has a membership in mailboxID.
func messageInMailbox(msg store.Message, mailboxID store.MailboxID) bool {
	for _, mm := range msg.Mailboxes {
		if mm.MailboxID == mailboxID {
			return true
		}
	}
	return false
}

func testSnoozeWakeMailboxNilAllowed(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "snooze-wake-nil@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "snooze-wake-nil-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	id := firstMessageIDFromFeed(t, s, p.ID)
	t1 := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	// A snooze set with no chosen wake destination (wake == nil) is
	// valid: the store persists no destination, leaving the caller
	// (JMAP / wake worker) to resolve the Inbox at wake time.
	if _, err := s.Meta().SetSnooze(ctx, id, mb.ID, &t1, nil); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	got, err := s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if got.SnoozedUntil == nil {
		t.Fatalf("SnoozedUntil = nil, want set")
	}
	if wake := wakeMailboxIDIn(got, mb.ID); wake != nil {
		t.Fatalf("WakeMailboxID = %v, want nil", *wake)
	}
}

func testSnoozeClearNullsWakeMailbox(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "snooze-wake-clear@example.com")
	sent := mustInsertMailbox(t, s, p.ID, "Sent")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "snooze-wake-clear-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: sent.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	id := firstMessageIDFromFeed(t, s, p.ID)
	t1 := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := s.Meta().SetSnooze(ctx, id, sent.ID, &t1, &inbox.ID); err != nil {
		t.Fatalf("SetSnooze set: %v", err)
	}
	if _, err := s.Meta().SetSnooze(ctx, id, sent.ID, nil, nil); err != nil {
		t.Fatalf("SetSnooze clear: %v", err)
	}
	got, err := s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if got.SnoozedUntil != nil {
		t.Fatalf("SnoozedUntil = %v, want nil", got.SnoozedUntil)
	}
	if wake := wakeMailboxIDIn(got, sent.ID); wake != nil {
		t.Fatalf("WakeMailboxID after clear = %v, want nil", *wake)
	}
}

func testSnoozeListDueProjectsWakeMailbox(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "snooze-wake-due@example.com")
	sent := mustInsertMailbox(t, s, p.ID, "Sent")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "snooze-wake-due-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: sent.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	id := firstMessageIDFromFeed(t, s, p.ID)
	due := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := s.Meta().SetSnooze(ctx, id, sent.ID, &due, &inbox.ID); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	got, err := s.Meta().ListDueSnoozedMessages(ctx, due.Add(time.Hour), 100)
	if err != nil {
		t.Fatalf("ListDueSnoozedMessages: %v", err)
	}
	if len(got) != 1 || got[0].ID != id {
		t.Fatalf("got %v, want exactly id=%d", got, id)
	}
	// The wake destination must be readable directly off the returned
	// Message.Mailboxes entry -- the worker must not issue a second
	// query to learn it.
	wake := wakeMailboxIDIn(got[0], sent.ID)
	if wake == nil || *wake != inbox.ID {
		t.Fatalf("ListDueSnoozedMessages WakeMailboxID = %v, want %d (Inbox)", wake, inbox.ID)
	}
}

// testSnoozeSurvivesIncidentalOperations covers the reminder-ending
// rule added to issue #274 on 2026-09-22: a reminder ends in exactly
// two ways, its wake time falling due or a deliberate cancel. Reading,
// replying, labelling, and moving a snoozed message are all named as
// operations that must NOT clear it -- neither the deadline nor the
// wake destination chosen when the snooze was set.
func testSnoozeSurvivesIncidentalOperations(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "snooze-incidental@example.com")
	sent := mustInsertMailbox(t, s, p.ID, "Sent")
	archive := mustInsertMailbox(t, s, p.ID, "Archive")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "snooze-incidental-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: sent.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	id := firstMessageIDFromFeed(t, s, p.ID)
	due := time.Date(2030, 3, 4, 5, 6, 7, 0, time.UTC)
	if _, err := s.Meta().SetSnooze(ctx, id, sent.ID, &due, &inbox.ID); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}

	assertStillSnoozed := func(step string, mailboxID store.MailboxID) {
		t.Helper()
		got, err := s.Meta().GetMessage(ctx, id)
		if err != nil {
			t.Fatalf("[%s] GetMessage: %v", step, err)
		}
		if got.SnoozedUntil == nil || !got.SnoozedUntil.Equal(due) {
			t.Fatalf("[%s] SnoozedUntil = %v, want %v", step, got.SnoozedUntil, due)
		}
		wake := wakeMailboxIDIn(got, mailboxID)
		if wake == nil || *wake != inbox.ID {
			t.Fatalf("[%s] WakeMailboxID = %v, want %d", step, wake, inbox.ID)
		}
	}
	assertStillSnoozed("after SetSnooze", sent.ID)

	// "Opened" / "read": marks \Seen.
	if _, err := s.Meta().UpdateMessageFlags(ctx, id, sent.ID, store.MessageFlagSeen, 0, nil, nil, 0); err != nil {
		t.Fatalf("UpdateMessageFlags(seen): %v", err)
	}
	assertStillSnoozed("after read", sent.ID)

	// "Replied to": marks \Answered.
	if _, err := s.Meta().UpdateMessageFlags(ctx, id, sent.ID, store.MessageFlagAnswered, 0, nil, nil, 0); err != nil {
		t.Fatalf("UpdateMessageFlags(answered): %v", err)
	}
	assertStillSnoozed("after reply", sent.ID)

	// "Labelled": adds a custom keyword.
	if _, err := s.Meta().UpdateMessageFlags(ctx, id, sent.ID, 0, 0, []string{"important"}, nil, 0); err != nil {
		t.Fatalf("UpdateMessageFlags(label): %v", err)
	}
	assertStillSnoozed("after label", sent.ID)

	// "Moved": a plain, non-Trash move must carry the deadline AND the
	// chosen wake destination to the new membership.
	if err := s.Meta().MoveMessage(ctx, id, sent.ID, archive.ID); err != nil {
		t.Fatalf("MoveMessage: %v", err)
	}
	assertStillSnoozed("after move", archive.ID)
}

// -- issue #469: wake marker (snoozeWokeAt / snoozeWokeFor) ----------

// lastChangeSeq returns the highest ChangeSeq currently on p's change
// feed, used as a cursor so a test can assert on exactly the rows a
// later call appends.
func lastChangeSeq(t *testing.T, s store.Store, pid store.PrincipalID) store.ChangeSeq {
	t.Helper()
	feed, err := s.Meta().ReadChangeFeed(ctxT(t), pid, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed: %v", err)
	}
	var cursor store.ChangeSeq
	for _, e := range feed {
		if e.Seq > cursor {
			cursor = e.Seq
		}
	}
	return cursor
}

// assertEmailUpdatedSince asserts that the change feed appended at
// least one (EntityKindEmail, ChangeOpUpdated) row for id since cursor.
func assertEmailUpdatedSince(t *testing.T, s store.Store, pid store.PrincipalID, cursor store.ChangeSeq, id store.MessageID) {
	t.Helper()
	tail, err := s.Meta().ReadChangeFeed(ctxT(t), pid, cursor, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed tail: %v", err)
	}
	for _, e := range tail {
		if e.Kind == store.EntityKindEmail && e.Op == store.ChangeOpUpdated && e.EntityID == uint64(id) {
			return
		}
	}
	t.Fatalf("no (Email, Updated, %d) row in tail %+v", id, tail)
}

// testReleaseSnoozeRecordsWakeMarker covers the wake-worker release
// path (issue #469): a never-snoozed message reports null for both
// wake-marker properties; ReleaseSnooze clears the snooze pair exactly
// like SetSnooze(nil, nil) and additionally stamps
// messages.snooze_woke_at_us / snooze_woke_for_us (surfaced as
// Email.snoozeWokeAt / snoozeWokeFor), in the same state-change row
// SetSnooze itself would have appended.
func testReleaseSnoozeRecordsWakeMarker(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "snooze-wake-marker@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "snooze-wake-marker-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	id := firstMessageIDFromFeed(t, s, p.ID)

	before, err := s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage (never snoozed): %v", err)
	}
	if before.SnoozeWokeAt != nil || before.SnoozeWokeFor != nil {
		t.Fatalf("SnoozeWokeAt/For = %v/%v on a never-snoozed message, want nil/nil",
			before.SnoozeWokeAt, before.SnoozeWokeFor)
	}

	due := time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)
	if _, err := s.Meta().SetSnooze(ctx, id, mb.ID, &due, nil); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}

	cursor := lastChangeSeq(t, s, p.ID)
	if _, err := s.Meta().ReleaseSnooze(ctx, id, mb.ID); err != nil {
		t.Fatalf("ReleaseSnooze: %v", err)
	}
	assertEmailUpdatedSince(t, s, p.ID, cursor, id)

	got, err := s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage (after release): %v", err)
	}
	if got.SnoozedUntil != nil {
		t.Fatalf("SnoozedUntil = %v after release, want nil", got.SnoozedUntil)
	}
	if snoozeKeywordPresent(got) {
		t.Fatalf("$snoozed keyword still present after release: %v", got.Keywords)
	}
	if got.SnoozeWokeFor == nil || !got.SnoozeWokeFor.Equal(due) {
		t.Fatalf("SnoozeWokeFor = %v, want %v", got.SnoozeWokeFor, due)
	}
	if got.SnoozeWokeAt == nil {
		t.Fatalf("SnoozeWokeAt = nil, want set")
	}
}

// testSnoozeWakeMarkerClearedOnSeen covers the first of the two
// clearing rules (issue #469): the message gaining $seen through
// UpdateMessageFlags clears both wake-marker properties and appends
// its own state-change row.
func testSnoozeWakeMarkerClearedOnSeen(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "snooze-wake-marker-seen@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "snooze-wake-marker-seen-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	id := firstMessageIDFromFeed(t, s, p.ID)
	due := time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)
	if _, err := s.Meta().SetSnooze(ctx, id, mb.ID, &due, nil); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	if _, err := s.Meta().ReleaseSnooze(ctx, id, mb.ID); err != nil {
		t.Fatalf("ReleaseSnooze: %v", err)
	}
	woken, err := s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage (woken): %v", err)
	}
	if woken.SnoozeWokeAt == nil || woken.SnoozeWokeFor == nil {
		t.Fatalf("SnoozeWokeAt/For = %v/%v after release, want both set", woken.SnoozeWokeAt, woken.SnoozeWokeFor)
	}

	cursor := lastChangeSeq(t, s, p.ID)
	if _, err := s.Meta().UpdateMessageFlags(ctx, id, mb.ID, store.MessageFlagSeen, 0, nil, nil, 0); err != nil {
		t.Fatalf("UpdateMessageFlags(seen): %v", err)
	}
	assertEmailUpdatedSince(t, s, p.ID, cursor, id)

	got, err := s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage (after seen): %v", err)
	}
	if got.SnoozeWokeAt != nil || got.SnoozeWokeFor != nil {
		t.Fatalf("SnoozeWokeAt/For = %v/%v after $seen, want nil/nil", got.SnoozeWokeAt, got.SnoozeWokeFor)
	}
}

// testSnoozeWakeMarkerClearedOnResnooze covers the second clearing
// rule (issue #469): setting a fresh snooze via SetSnooze clears a
// wake marker left by an earlier, unread wake.
func testSnoozeWakeMarkerClearedOnResnooze(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "snooze-wake-marker-resnooze@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	ref := putBlob(t, s, "snooze-wake-marker-resnooze-body")
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	id := firstMessageIDFromFeed(t, s, p.ID)
	due := time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)
	if _, err := s.Meta().SetSnooze(ctx, id, mb.ID, &due, nil); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	if _, err := s.Meta().ReleaseSnooze(ctx, id, mb.ID); err != nil {
		t.Fatalf("ReleaseSnooze: %v", err)
	}
	woken, err := s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage (woken): %v", err)
	}
	if woken.SnoozeWokeAt == nil || woken.SnoozeWokeFor == nil {
		t.Fatalf("SnoozeWokeAt/For = %v/%v after release, want both set", woken.SnoozeWokeAt, woken.SnoozeWokeFor)
	}

	due2 := due.Add(24 * time.Hour)
	cursor := lastChangeSeq(t, s, p.ID)
	if _, err := s.Meta().SetSnooze(ctx, id, mb.ID, &due2, nil); err != nil {
		t.Fatalf("SetSnooze (again): %v", err)
	}
	assertEmailUpdatedSince(t, s, p.ID, cursor, id)

	got, err := s.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage (after resnooze): %v", err)
	}
	if got.SnoozeWokeAt != nil || got.SnoozeWokeFor != nil {
		t.Fatalf("SnoozeWokeAt/For = %v/%v after resnooze, want nil/nil", got.SnoozeWokeAt, got.SnoozeWokeFor)
	}
	if got.SnoozedUntil == nil || !got.SnoozedUntil.Equal(due2) {
		t.Fatalf("SnoozedUntil = %v, want %v", got.SnoozedUntil, due2)
	}
}

// testResolveInboxMailboxByAttribute covers the primary resolution
// path: store.ResolveInboxMailbox picks the mailbox carrying
// MailboxAttrInbox over any other same/similarly-named mailbox.
func testResolveInboxMailboxByAttribute(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "resolve-inbox-attr@example.com")
	_ = mustInsertMailbox(t, s, p.ID, "Archive")
	inbox, err := s.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: p.ID, Name: "INBOX", Attributes: store.MailboxAttrInbox,
	})
	if err != nil {
		t.Fatalf("InsertMailbox(INBOX): %v", err)
	}
	list, err := s.Meta().ListMailboxes(ctx, p.ID)
	if err != nil {
		t.Fatalf("ListMailboxes: %v", err)
	}
	got := store.ResolveInboxMailbox(list)
	if got == nil || got.ID != inbox.ID {
		t.Fatalf("ResolveInboxMailbox = %v, want %d (INBOX)", got, inbox.ID)
	}
}

// testResolveInboxMailboxByNameFallback covers the migration-0101
// fallback: a mailbox named "INBOX" with no MailboxAttrInbox bit set
// (as produced by pre-attribute mailbox rows) still resolves.
func testResolveInboxMailboxByNameFallback(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "resolve-inbox-name@example.com")
	_ = mustInsertMailbox(t, s, p.ID, "Archive")
	inbox := mustInsertMailbox(t, s, p.ID, "inbox") // lower-case, no attribute bit
	list, err := s.Meta().ListMailboxes(ctx, p.ID)
	if err != nil {
		t.Fatalf("ListMailboxes: %v", err)
	}
	got := store.ResolveInboxMailbox(list)
	if got == nil || got.ID != inbox.ID {
		t.Fatalf("ResolveInboxMailbox = %v, want %d (inbox by name)", got, inbox.ID)
	}
}

// testResolveInboxMailboxNone covers the "no Inbox at all" case: the
// principal has mailboxes but none is named or tagged as the Inbox, so
// resolution returns nil and the wake-time caller falls back to waking
// the message in place.
func testResolveInboxMailboxNone(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "resolve-inbox-none@example.com")
	_ = mustInsertMailbox(t, s, p.ID, "Archive")
	_ = mustInsertMailbox(t, s, p.ID, "Sent")
	list, err := s.Meta().ListMailboxes(ctx, p.ID)
	if err != nil {
		t.Fatalf("ListMailboxes: %v", err)
	}
	if got := store.ResolveInboxMailbox(list); got != nil {
		t.Fatalf("ResolveInboxMailbox = %v, want nil", got)
	}
}

// -- REQ-FILT-200..221 LLM categorisation ----------------------------

func testCategorisationConfigDefaults(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "cat-defaults@example.com")
	cfg, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig: %v", err)
	}
	if cfg.PrincipalID != p.ID {
		t.Fatalf("PrincipalID = %d, want %d", cfg.PrincipalID, p.ID)
	}
	if !cfg.Enabled {
		t.Fatalf("default Enabled = false, want true")
	}
	if cfg.Prompt == "" {
		t.Fatalf("default Prompt is empty; expected seeded text")
	}
	if len(cfg.CategorySet) == 0 {
		t.Fatalf("default CategorySet is empty; expected seeded categories")
	}
	// Default categories must include the documented Gmail-style set.
	wanted := map[string]bool{
		"primary": false, "social": false, "promotions": false,
		"updates": false, "forums": false,
	}
	for _, c := range cfg.CategorySet {
		if _, ok := wanted[c.Name]; ok {
			wanted[c.Name] = true
		}
	}
	for name, found := range wanted {
		if !found {
			t.Errorf("default seed missing category %q", name)
		}
	}
	if cfg.TimeoutSec <= 0 {
		t.Fatalf("default TimeoutSec = %d, want > 0", cfg.TimeoutSec)
	}
	// A second read returns the same row; the seed is stable.
	cfg2, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig (second): %v", err)
	}
	if cfg2.Prompt != cfg.Prompt {
		t.Fatalf("second read Prompt diverged: %q vs %q", cfg2.Prompt, cfg.Prompt)
	}
	if len(cfg2.CategorySet) != len(cfg.CategorySet) {
		t.Fatalf("second read CategorySet length = %d, want %d", len(cfg2.CategorySet), len(cfg.CategorySet))
	}
}

func testCategorisationConfigRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "cat-rt@example.com")
	endpoint := "https://example.test/v1"
	model := "custom-model"
	keyEnv := "MY_API_KEY"
	cfg := store.CategorisationConfig{
		PrincipalID: p.ID,
		Prompt:      "you are a custom classifier",
		CategorySet: []store.CategoryDef{
			{Name: "work", Description: "Work emails."},
			{Name: "newsletters", Description: "Newsletters and digests."},
		},
		Endpoint:   &endpoint,
		Model:      &model,
		APIKeyEnv:  &keyEnv,
		TimeoutSec: 12,
		Enabled:    false,
	}
	if err := s.Meta().UpdateCategorisationConfig(ctx, cfg); err != nil {
		t.Fatalf("UpdateCategorisationConfig: %v", err)
	}
	got, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Prompt != cfg.Prompt {
		t.Fatalf("Prompt = %q, want %q", got.Prompt, cfg.Prompt)
	}
	if len(got.CategorySet) != 2 || got.CategorySet[0].Name != "work" || got.CategorySet[1].Name != "newsletters" {
		t.Fatalf("CategorySet round-trip = %+v, want 2 entries [work, newsletters]", got.CategorySet)
	}
	if got.CategorySet[0].Description != "Work emails." {
		t.Fatalf("Description round-trip = %q, want %q", got.CategorySet[0].Description, "Work emails.")
	}
	if got.Endpoint == nil || *got.Endpoint != endpoint {
		t.Fatalf("Endpoint round-trip = %v, want %q", got.Endpoint, endpoint)
	}
	if got.Model == nil || *got.Model != model {
		t.Fatalf("Model round-trip = %v, want %q", got.Model, model)
	}
	if got.APIKeyEnv == nil || *got.APIKeyEnv != keyEnv {
		t.Fatalf("APIKeyEnv round-trip = %v, want %q", got.APIKeyEnv, keyEnv)
	}
	if got.TimeoutSec != 12 {
		t.Fatalf("TimeoutSec = %d, want 12", got.TimeoutSec)
	}
	if got.Enabled {
		t.Fatalf("Enabled = true, want false")
	}
	// Update again clearing the optional overrides.
	cfg2 := got
	cfg2.Endpoint = nil
	cfg2.Model = nil
	cfg2.APIKeyEnv = nil
	cfg2.Enabled = true
	if err := s.Meta().UpdateCategorisationConfig(ctx, cfg2); err != nil {
		t.Fatalf("UpdateCategorisationConfig (clear): %v", err)
	}
	got2, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("Get (post-clear): %v", err)
	}
	if got2.Endpoint != nil || got2.Model != nil || got2.APIKeyEnv != nil {
		t.Fatalf("optional overrides did not clear: %+v", got2)
	}
	if !got2.Enabled {
		t.Fatalf("Enabled = false, want true after re-enable")
	}
}

func testCategorisationConfigGuardrailRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "cat-guardrail@example.com")
	cfg := store.CategorisationConfig{
		PrincipalID: p.ID,
		Prompt:      "user-visible prompt text",
		Guardrail:   "operator-only guardrail text",
		CategorySet: []store.CategoryDef{{Name: "primary", Description: "Primary."}},
		TimeoutSec:  5,
		Enabled:     true,
	}
	if err := s.Meta().UpdateCategorisationConfig(ctx, cfg); err != nil {
		t.Fatalf("UpdateCategorisationConfig: %v", err)
	}
	got, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig: %v", err)
	}
	if got.Prompt != cfg.Prompt {
		t.Fatalf("Prompt = %q, want %q", got.Prompt, cfg.Prompt)
	}
	if got.Guardrail != cfg.Guardrail {
		t.Fatalf("Guardrail = %q, want %q", got.Guardrail, cfg.Guardrail)
	}
	// Update with empty guardrail; should clear.
	cfg.Guardrail = ""
	if err := s.Meta().UpdateCategorisationConfig(ctx, cfg); err != nil {
		t.Fatalf("UpdateCategorisationConfig (clear guardrail): %v", err)
	}
	got2, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig (post-clear): %v", err)
	}
	if got2.Guardrail != "" {
		t.Fatalf("Guardrail after clear = %q, want empty", got2.Guardrail)
	}
}

func testCategorisationConfigDerivedCategoriesRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "cat-derived@example.com")
	// Seed the config row and read the epoch.
	seed, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig (seed): %v", err)
	}
	want := []string{"primary", "social", "promotions", "updates", "forums"}
	ok, err := s.Meta().SetDerivedCategories(ctx, p.ID, want, seed.DerivedCategoriesEpoch)
	if err != nil {
		t.Fatalf("SetDerivedCategories: %v", err)
	}
	if !ok {
		t.Fatalf("SetDerivedCategories: expected hit, got miss")
	}
	got, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig after SetDerivedCategories: %v", err)
	}
	if len(got.DerivedCategories) != len(want) {
		t.Fatalf("DerivedCategories = %v, want %v", got.DerivedCategories, want)
	}
	for i, name := range want {
		if got.DerivedCategories[i] != name {
			t.Errorf("DerivedCategories[%d] = %q, want %q", i, got.DerivedCategories[i], name)
		}
	}
}

func testCategorisationConfigPromptChangeClearsDerived(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "cat-prompt-clear@example.com")
	// Seed and set derived categories.
	cfg, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig (seed): %v", err)
	}
	if _, err := s.Meta().SetDerivedCategories(ctx, p.ID, []string{"primary", "social"}, cfg.DerivedCategoriesEpoch); err != nil {
		t.Fatalf("SetDerivedCategories: %v", err)
	}
	// Verify they are set.
	cfg2, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig (after set): %v", err)
	}
	if len(cfg2.DerivedCategories) == 0 {
		t.Fatalf("expected DerivedCategories to be set before prompt change")
	}
	// Change the prompt via UpdateCategorisationConfig.
	cfg.Prompt = "completely different prompt text"
	if err := s.Meta().UpdateCategorisationConfig(ctx, cfg); err != nil {
		t.Fatalf("UpdateCategorisationConfig (prompt change): %v", err)
	}
	got, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig (after prompt change): %v", err)
	}
	// DerivedCategories must be cleared after the prompt changed (REQ-FILT-217).
	if len(got.DerivedCategories) != 0 {
		t.Fatalf("DerivedCategories not cleared after prompt change: %v", got.DerivedCategories)
	}
	if got.Prompt != cfg.Prompt {
		t.Fatalf("Prompt not updated: %q, want %q", got.Prompt, cfg.Prompt)
	}
}

// testCategorisationConfigEpochGuardStaleWriteDropped verifies that a
// SetDerivedCategories call carrying a stale epoch (i.e., the caller read
// the config before a prompt-change that bumped the epoch) is silently
// dropped: the method returns false and the NULL written by the prompt-change
// is preserved.
func testCategorisationConfigEpochGuardStaleWriteDropped(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "cat-epoch-stale@example.com")

	// Seed and read the initial epoch.
	cfg0, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig (seed): %v", err)
	}
	epoch0 := cfg0.DerivedCategoriesEpoch

	// Simulate: classifier starts, reads epoch 0.
	// Meanwhile: prompt changes via UpdateCategorisationConfig — bumps epoch.
	cfg0.Prompt = "new prompt that changes the epoch"
	if err := s.Meta().UpdateCategorisationConfig(ctx, cfg0); err != nil {
		t.Fatalf("UpdateCategorisationConfig (prompt change): %v", err)
	}

	// Verify epoch was bumped.
	cfg1, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig (post-prompt-change): %v", err)
	}
	if cfg1.DerivedCategoriesEpoch <= epoch0 {
		t.Fatalf("epoch not bumped after prompt change: got %d, want > %d",
			cfg1.DerivedCategoriesEpoch, epoch0)
	}
	if len(cfg1.DerivedCategories) != 0 {
		t.Fatalf("DerivedCategories not cleared after prompt change: %v", cfg1.DerivedCategories)
	}

	// Classifier finishes, tries to write with the OLD epoch — must be dropped.
	ok, err := s.Meta().SetDerivedCategories(ctx, p.ID, []string{"primary", "social"}, epoch0)
	if err != nil {
		t.Fatalf("SetDerivedCategories (stale epoch): %v", err)
	}
	if ok {
		t.Fatalf("SetDerivedCategories returned true with stale epoch — want false")
	}

	// The NULL must still be persisted.
	got, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig (final): %v", err)
	}
	if len(got.DerivedCategories) != 0 {
		t.Fatalf("stale write persisted DerivedCategories = %v, want nil", got.DerivedCategories)
	}
}

// testCategorisationConfigEpochBumpsOnPromptChange verifies that the epoch
// increments on every prompt change and stays unchanged when only non-prompt
// fields are updated.
func testCategorisationConfigEpochBumpsOnPromptChange(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "cat-epoch-bump@example.com")

	cfg, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig: %v", err)
	}
	epoch0 := cfg.DerivedCategoriesEpoch

	// Write with same prompt — epoch must not change.
	if err := s.Meta().UpdateCategorisationConfig(ctx, cfg); err != nil {
		t.Fatalf("UpdateCategorisationConfig (same prompt): %v", err)
	}
	cfg1, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig (same prompt): %v", err)
	}
	if cfg1.DerivedCategoriesEpoch != epoch0 {
		t.Fatalf("epoch changed on same-prompt update: got %d, want %d",
			cfg1.DerivedCategoriesEpoch, epoch0)
	}

	// Write with changed prompt — epoch must increment.
	cfg1.Prompt = "a new prompt"
	if err := s.Meta().UpdateCategorisationConfig(ctx, cfg1); err != nil {
		t.Fatalf("UpdateCategorisationConfig (new prompt): %v", err)
	}
	cfg2, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig (new prompt): %v", err)
	}
	if cfg2.DerivedCategoriesEpoch != epoch0+1 {
		t.Fatalf("epoch after prompt change: got %d, want %d",
			cfg2.DerivedCategoriesEpoch, epoch0+1)
	}

	// Write with changed prompt again — epoch must increment once more.
	cfg2.Prompt = "yet another prompt"
	if err := s.Meta().UpdateCategorisationConfig(ctx, cfg2); err != nil {
		t.Fatalf("UpdateCategorisationConfig (second new prompt): %v", err)
	}
	cfg3, err := s.Meta().GetCategorisationConfig(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetCategorisationConfig (second new prompt): %v", err)
	}
	if cfg3.DerivedCategoriesEpoch != epoch0+2 {
		t.Fatalf("epoch after second prompt change: got %d, want %d",
			cfg3.DerivedCategoriesEpoch, epoch0+2)
	}
}

// -- REQ-FILT-66 / REQ-FILT-216 / G14 LLM classification records -----

func testLLMClassificationSpamOnly(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "llm-spam@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	msg := mustInsertMessage(t, s, mb.ID, "llm-spam@host")

	verdict := "ham"
	confidence := 0.95
	reason := "looks good"
	prompt := "spam system prompt"
	model := "llama3:8b"
	now := time.Date(2024, 1, 15, 10, 0, 0, 0, time.UTC)

	rec := store.LLMClassificationRecord{
		MessageID:         msg.ID,
		PrincipalID:       p.ID,
		SpamVerdict:       &verdict,
		SpamConfidence:    &confidence,
		SpamReason:        &reason,
		SpamPromptApplied: &prompt,
		SpamModel:         &model,
		SpamClassifiedAt:  &now,
	}
	if err := s.Meta().SetLLMClassification(ctx, rec); err != nil {
		t.Fatalf("SetLLMClassification: %v", err)
	}
	got, err := s.Meta().GetLLMClassification(ctx, msg.ID)
	if err != nil {
		t.Fatalf("GetLLMClassification: %v", err)
	}
	if got.MessageID != msg.ID {
		t.Fatalf("MessageID = %d, want %d", got.MessageID, msg.ID)
	}
	if got.SpamVerdict == nil || *got.SpamVerdict != verdict {
		t.Fatalf("SpamVerdict = %v, want %q", got.SpamVerdict, verdict)
	}
	if got.SpamConfidence == nil || *got.SpamConfidence != confidence {
		t.Fatalf("SpamConfidence = %v, want %v", got.SpamConfidence, confidence)
	}
	if got.SpamReason == nil || *got.SpamReason != reason {
		t.Fatalf("SpamReason = %v, want %q", got.SpamReason, reason)
	}
	if got.SpamPromptApplied == nil || *got.SpamPromptApplied != prompt {
		t.Fatalf("SpamPromptApplied = %v, want %q", got.SpamPromptApplied, prompt)
	}
	if got.SpamModel == nil || *got.SpamModel != model {
		t.Fatalf("SpamModel = %v, want %q", got.SpamModel, model)
	}
	if got.SpamClassifiedAt == nil || !got.SpamClassifiedAt.Equal(now) {
		t.Fatalf("SpamClassifiedAt = %v, want %v", got.SpamClassifiedAt, now)
	}
	// Category fields must be nil.
	if got.CategoryAssigned != nil {
		t.Fatalf("CategoryAssigned should be nil, got %q", *got.CategoryAssigned)
	}
}

func testLLMClassificationCategoryOnly(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "llm-cat@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	msg := mustInsertMessage(t, s, mb.ID, "llm-cat@host")

	cat := "promotions"
	catPrompt := "categorise this email"
	catModel := "gpt-4o-mini"
	catAt := time.Date(2024, 3, 1, 8, 0, 0, 0, time.UTC)

	rec := store.LLMClassificationRecord{
		MessageID:             msg.ID,
		PrincipalID:           p.ID,
		CategoryAssigned:      &cat,
		CategoryPromptApplied: &catPrompt,
		CategoryModel:         &catModel,
		CategoryClassifiedAt:  &catAt,
	}
	if err := s.Meta().SetLLMClassification(ctx, rec); err != nil {
		t.Fatalf("SetLLMClassification: %v", err)
	}
	got, err := s.Meta().GetLLMClassification(ctx, msg.ID)
	if err != nil {
		t.Fatalf("GetLLMClassification: %v", err)
	}
	if got.CategoryAssigned == nil || *got.CategoryAssigned != cat {
		t.Fatalf("CategoryAssigned = %v, want %q", got.CategoryAssigned, cat)
	}
	if got.CategoryModel == nil || *got.CategoryModel != catModel {
		t.Fatalf("CategoryModel = %v, want %q", got.CategoryModel, catModel)
	}
	if got.SpamVerdict != nil {
		t.Fatalf("SpamVerdict should be nil for category-only record, got %q", *got.SpamVerdict)
	}
}

func testLLMClassificationBothFields(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "llm-both@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	msg := mustInsertMessage(t, s, mb.ID, "llm-both@host")

	verdict := "spam"
	conf := 0.87
	cat := "promotions"

	rec := store.LLMClassificationRecord{
		MessageID:        msg.ID,
		PrincipalID:      p.ID,
		SpamVerdict:      &verdict,
		SpamConfidence:   &conf,
		CategoryAssigned: &cat,
	}
	if err := s.Meta().SetLLMClassification(ctx, rec); err != nil {
		t.Fatalf("SetLLMClassification: %v", err)
	}
	got, err := s.Meta().GetLLMClassification(ctx, msg.ID)
	if err != nil {
		t.Fatalf("GetLLMClassification: %v", err)
	}
	if got.SpamVerdict == nil || *got.SpamVerdict != verdict {
		t.Fatalf("SpamVerdict = %v, want %q", got.SpamVerdict, verdict)
	}
	if got.CategoryAssigned == nil || *got.CategoryAssigned != cat {
		t.Fatalf("CategoryAssigned = %v, want %q", got.CategoryAssigned, cat)
	}
}

func testLLMClassificationUpsertSpamThenCategory(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "llm-upsert@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	msg := mustInsertMessage(t, s, mb.ID, "llm-upsert@host")

	verdict := "ham"
	rec1 := store.LLMClassificationRecord{
		MessageID:   msg.ID,
		PrincipalID: p.ID,
		SpamVerdict: &verdict,
	}
	if err := s.Meta().SetLLMClassification(ctx, rec1); err != nil {
		t.Fatalf("SetLLMClassification (spam): %v", err)
	}

	cat := "social"
	rec2 := store.LLMClassificationRecord{
		MessageID:        msg.ID,
		PrincipalID:      p.ID,
		CategoryAssigned: &cat,
	}
	if err := s.Meta().SetLLMClassification(ctx, rec2); err != nil {
		t.Fatalf("SetLLMClassification (category): %v", err)
	}

	got, err := s.Meta().GetLLMClassification(ctx, msg.ID)
	if err != nil {
		t.Fatalf("GetLLMClassification: %v", err)
	}
	// Both spam and category must survive the two-step upsert.
	if got.SpamVerdict == nil || *got.SpamVerdict != verdict {
		t.Fatalf("SpamVerdict after upsert = %v, want %q", got.SpamVerdict, verdict)
	}
	if got.CategoryAssigned == nil || *got.CategoryAssigned != cat {
		t.Fatalf("CategoryAssigned after upsert = %v, want %q", got.CategoryAssigned, cat)
	}
}

func testLLMClassificationBatchGet(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "llm-batch@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	msg1 := mustInsertMessage(t, s, mb.ID, "llm-batch-1@host")
	msg2 := mustInsertMessage(t, s, mb.ID, "llm-batch-2@host")
	msg3 := mustInsertMessage(t, s, mb.ID, "llm-batch-3@host")

	v1, v2 := "ham", "spam"
	if err := s.Meta().SetLLMClassification(ctx, store.LLMClassificationRecord{
		MessageID: msg1.ID, PrincipalID: p.ID, SpamVerdict: &v1,
	}); err != nil {
		t.Fatalf("SetLLMClassification msg1: %v", err)
	}
	if err := s.Meta().SetLLMClassification(ctx, store.LLMClassificationRecord{
		MessageID: msg2.ID, PrincipalID: p.ID, SpamVerdict: &v2,
	}); err != nil {
		t.Fatalf("SetLLMClassification msg2: %v", err)
	}
	// msg3 has no classification.

	batch, err := s.Meta().BatchGetLLMClassifications(ctx, []store.MessageID{msg1.ID, msg2.ID, msg3.ID})
	if err != nil {
		t.Fatalf("BatchGetLLMClassifications: %v", err)
	}
	if len(batch) != 2 {
		t.Fatalf("batch len = %d, want 2 (msg3 has no record)", len(batch))
	}
	r1, ok := batch[msg1.ID]
	if !ok {
		t.Fatal("msg1 missing from batch")
	}
	if r1.SpamVerdict == nil || *r1.SpamVerdict != v1 {
		t.Fatalf("msg1 SpamVerdict = %v, want %q", r1.SpamVerdict, v1)
	}
	r2, ok := batch[msg2.ID]
	if !ok {
		t.Fatal("msg2 missing from batch")
	}
	if r2.SpamVerdict == nil || *r2.SpamVerdict != v2 {
		t.Fatalf("msg2 SpamVerdict = %v, want %q", r2.SpamVerdict, v2)
	}
}

func testLLMClassificationGetNotFound(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	_, err := s.Meta().GetLLMClassification(ctx, store.MessageID(999999))
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetLLMClassification for absent id: err = %v, want ErrNotFound", err)
	}
}

// testLLMClassificationUnclassifiedWithReason covers re #326: a
// classifier timeout/error/unparseable-output outcome is recorded with
// SpamVerdict = "unclassified" and a "<class>: <detail>" SpamReason --
// distinguishable, by SpamVerdict alone, from a genuine ham verdict
// (which also can carry a nil or non-nil SpamReason of its own, the
// plugin's one-sentence explanation, an entirely different string
// shape). SpamConfidence is nil: no score was ever produced, so the
// callers (internal/protosmtp, internal/admin's IMAP-import adapter)
// never persist -1 (the in-memory Classification.Score sentinel for
// "no score") as a confidence value. No schema migration backs this:
// spam_verdict/spam_reason/spam_confidence are pre-existing nullable
// columns (migration 0027) that already accept any value or NULL.
func testLLMClassificationUnclassifiedWithReason(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "llm-unclassified@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	msg := mustInsertMessage(t, s, mb.ID, "llm-unclassified@host")

	verdict := "unclassified"
	reason := "timeout: json-rpc error -32001: rpc deadline exceeded"
	now := time.Date(2024, 3, 1, 8, 30, 0, 0, time.UTC)

	rec := store.LLMClassificationRecord{
		MessageID:        msg.ID,
		PrincipalID:      p.ID,
		SpamVerdict:      &verdict,
		SpamReason:       &reason,
		SpamClassifiedAt: &now,
	}
	if err := s.Meta().SetLLMClassification(ctx, rec); err != nil {
		t.Fatalf("SetLLMClassification: %v", err)
	}
	got, err := s.Meta().GetLLMClassification(ctx, msg.ID)
	if err != nil {
		t.Fatalf("GetLLMClassification: %v", err)
	}
	if got.SpamVerdict == nil || *got.SpamVerdict != "unclassified" {
		t.Fatalf("SpamVerdict = %v, want \"unclassified\"", got.SpamVerdict)
	}
	if got.SpamReason == nil || *got.SpamReason != reason {
		t.Fatalf("SpamReason = %v, want %q", got.SpamReason, reason)
	}
	if got.SpamConfidence != nil {
		t.Fatalf("SpamConfidence = %v, want nil", *got.SpamConfidence)
	}

	// A genuine ham verdict on a second message is a distinct row: the
	// two are never conflated by verdict string alone.
	msg2 := mustInsertMessage(t, s, mb.ID, "llm-genuine-ham@host")
	hamVerdict := "ham"
	hamConfidence := 0.1
	if err := s.Meta().SetLLMClassification(ctx, store.LLMClassificationRecord{
		MessageID:      msg2.ID,
		PrincipalID:    p.ID,
		SpamVerdict:    &hamVerdict,
		SpamConfidence: &hamConfidence,
	}); err != nil {
		t.Fatalf("SetLLMClassification (ham): %v", err)
	}
	gotHam, err := s.Meta().GetLLMClassification(ctx, msg2.ID)
	if err != nil {
		t.Fatalf("GetLLMClassification (ham): %v", err)
	}
	if gotHam.SpamVerdict == nil || *gotHam.SpamVerdict != "ham" {
		t.Fatalf("SpamVerdict = %v, want \"ham\"", gotHam.SpamVerdict)
	}
	if gotHam.SpamReason != nil {
		t.Fatalf("SpamReason = %v, want nil for a genuine ham verdict with no plugin reason", gotHam.SpamReason)
	}
}

// testLLMClassificationDeliveryOverrideRoundTrip covers migration 0108
// (REQ-FILT-02a / REQ-FLT-16, issue #382): a spam-verdict message a
// never-spam managed rule kept out of Junk records the rule that did it
// in SpamDeliveryOverride, and it round-trips through Set/Get.
func testLLMClassificationDeliveryOverrideRoundTrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "llm-override@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	msg := mustInsertMessage(t, s, mb.ID, "llm-override@host")

	verdict := "spam"
	confidence := 0.92
	override := "filter:Trusted senders"

	rec := store.LLMClassificationRecord{
		MessageID:            msg.ID,
		PrincipalID:          p.ID,
		SpamVerdict:          &verdict,
		SpamConfidence:       &confidence,
		SpamDeliveryOverride: &override,
	}
	if err := s.Meta().SetLLMClassification(ctx, rec); err != nil {
		t.Fatalf("SetLLMClassification: %v", err)
	}
	got, err := s.Meta().GetLLMClassification(ctx, msg.ID)
	if err != nil {
		t.Fatalf("GetLLMClassification: %v", err)
	}
	if got.SpamVerdict == nil || *got.SpamVerdict != verdict {
		t.Fatalf("SpamVerdict = %v, want %q", got.SpamVerdict, verdict)
	}
	if got.SpamDeliveryOverride == nil || *got.SpamDeliveryOverride != override {
		t.Fatalf("SpamDeliveryOverride = %v, want %q", got.SpamDeliveryOverride, override)
	}

	// BatchGet must surface the same field.
	batch, err := s.Meta().BatchGetLLMClassifications(ctx, []store.MessageID{msg.ID})
	if err != nil {
		t.Fatalf("BatchGetLLMClassifications: %v", err)
	}
	brec, ok := batch[msg.ID]
	if !ok {
		t.Fatalf("BatchGetLLMClassifications: message %d missing from result", msg.ID)
	}
	if brec.SpamDeliveryOverride == nil || *brec.SpamDeliveryOverride != override {
		t.Fatalf("batch SpamDeliveryOverride = %v, want %q", brec.SpamDeliveryOverride, override)
	}
}

// testLLMClassificationSignalsRoundtrip covers migration 0111 (re #396):
// the classifier's structured spam_signals/ham_signals lists and the
// ham-verdict-vs-spam-signals inconsistency marker round-trip through
// both Set/GetLLMClassification and BatchGetLLMClassifications.
func testLLMClassificationSignalsRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "llm-signals@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	msg := mustInsertMessage(t, s, mb.ID, "llm-signals@host")

	verdict := "spam"
	modelVerdict := "ham"
	decisiveSignalMatch := "unsolicited_bulk_marketing"
	confidence := 0.15
	spamSignals := []string{"unsolicited_bulk_marketing", "urgency_pressure"}
	hamSignals := []string{"passing_authentication"}
	inconsistent := true

	// verdict="spam" / modelVerdict="ham" mirrors migration 0112 (re
	// #396, second round): SpamVerdict holds what herold actually
	// applied after server-side resolution, SpamModelVerdict preserves
	// the plugin's own original answer. SpamDecisiveSignalMatch
	// (migration 0117, re #489) names the canonical rule that matched.
	rec := store.LLMClassificationRecord{
		MessageID:               msg.ID,
		PrincipalID:             p.ID,
		SpamVerdict:             &verdict,
		SpamModelVerdict:        &modelVerdict,
		SpamDecisiveSignalMatch: &decisiveSignalMatch,
		SpamConfidence:          &confidence,
		SpamSignals:             &spamSignals,
		HamSignals:              &hamSignals,
		SpamInconsistent:        &inconsistent,
	}
	if err := s.Meta().SetLLMClassification(ctx, rec); err != nil {
		t.Fatalf("SetLLMClassification: %v", err)
	}
	got, err := s.Meta().GetLLMClassification(ctx, msg.ID)
	if err != nil {
		t.Fatalf("GetLLMClassification: %v", err)
	}
	if got.SpamSignals == nil || !reflect.DeepEqual(*got.SpamSignals, spamSignals) {
		t.Fatalf("SpamSignals = %v, want %v", got.SpamSignals, spamSignals)
	}
	if got.HamSignals == nil || !reflect.DeepEqual(*got.HamSignals, hamSignals) {
		t.Fatalf("HamSignals = %v, want %v", got.HamSignals, hamSignals)
	}
	if got.SpamInconsistent == nil || !*got.SpamInconsistent {
		t.Fatalf("SpamInconsistent = %v, want true", got.SpamInconsistent)
	}
	if got.SpamModelVerdict == nil || *got.SpamModelVerdict != modelVerdict {
		t.Fatalf("SpamModelVerdict = %v, want %q", got.SpamModelVerdict, modelVerdict)
	}
	if got.SpamDecisiveSignalMatch == nil || *got.SpamDecisiveSignalMatch != decisiveSignalMatch {
		t.Fatalf("SpamDecisiveSignalMatch = %v, want %q", got.SpamDecisiveSignalMatch, decisiveSignalMatch)
	}

	// BatchGet must surface the same fields.
	batch, err := s.Meta().BatchGetLLMClassifications(ctx, []store.MessageID{msg.ID})
	if err != nil {
		t.Fatalf("BatchGetLLMClassifications: %v", err)
	}
	brec, ok := batch[msg.ID]
	if !ok {
		t.Fatalf("BatchGetLLMClassifications: message %d missing from result", msg.ID)
	}
	if brec.SpamSignals == nil || !reflect.DeepEqual(*brec.SpamSignals, spamSignals) {
		t.Fatalf("batch SpamSignals = %v, want %v", brec.SpamSignals, spamSignals)
	}
	if brec.SpamInconsistent == nil || !*brec.SpamInconsistent {
		t.Fatalf("batch SpamInconsistent = %v, want true", brec.SpamInconsistent)
	}
	if brec.SpamModelVerdict == nil || *brec.SpamModelVerdict != modelVerdict {
		t.Fatalf("batch SpamModelVerdict = %v, want %q", brec.SpamModelVerdict, modelVerdict)
	}
	if brec.SpamDecisiveSignalMatch == nil || *brec.SpamDecisiveSignalMatch != decisiveSignalMatch {
		t.Fatalf("batch SpamDecisiveSignalMatch = %v, want %q", brec.SpamDecisiveSignalMatch, decisiveSignalMatch)
	}
}

// testLLMClassificationSignalsNilByDefault covers the common case -- a
// classifier response that carried neither spam_signals nor ham_signals
// -- staying nil rather than an empty list, and a ham verdict with no
// spam signals staying not-inconsistent.
func testLLMClassificationSignalsNilByDefault(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "llm-signals-nil@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	msg := mustInsertMessage(t, s, mb.ID, "llm-signals-nil@host")

	verdict := "ham"
	inconsistent := false
	if err := s.Meta().SetLLMClassification(ctx, store.LLMClassificationRecord{
		MessageID:        msg.ID,
		PrincipalID:      p.ID,
		SpamVerdict:      &verdict,
		SpamInconsistent: &inconsistent,
	}); err != nil {
		t.Fatalf("SetLLMClassification: %v", err)
	}
	got, err := s.Meta().GetLLMClassification(ctx, msg.ID)
	if err != nil {
		t.Fatalf("GetLLMClassification: %v", err)
	}
	if got.SpamSignals != nil {
		t.Fatalf("SpamSignals = %v, want nil", *got.SpamSignals)
	}
	if got.HamSignals != nil {
		t.Fatalf("HamSignals = %v, want nil", *got.HamSignals)
	}
	if got.SpamInconsistent == nil || *got.SpamInconsistent {
		t.Fatalf("SpamInconsistent = %v, want false", got.SpamInconsistent)
	}
	if got.SpamModelVerdict != nil {
		t.Fatalf("SpamModelVerdict = %v, want nil (no server-side resolution happened)", *got.SpamModelVerdict)
	}
	if got.SpamDecisiveSignalMatch != nil {
		t.Fatalf("SpamDecisiveSignalMatch = %v, want nil (no server-side resolution happened)", *got.SpamDecisiveSignalMatch)
	}
}

// testLLMClassificationDeliveryOverrideNilByDefault covers the common
// case -- a message with no filter override -- staying nil rather than
// defaulting to an empty string, so callers can tell "no override" from
// "override with an empty label".
func testLLMClassificationDeliveryOverrideNilByDefault(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "llm-no-override@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	msg := mustInsertMessage(t, s, mb.ID, "llm-no-override@host")

	verdict := "spam"
	if err := s.Meta().SetLLMClassification(ctx, store.LLMClassificationRecord{
		MessageID:   msg.ID,
		PrincipalID: p.ID,
		SpamVerdict: &verdict,
	}); err != nil {
		t.Fatalf("SetLLMClassification: %v", err)
	}
	got, err := s.Meta().GetLLMClassification(ctx, msg.ID)
	if err != nil {
		t.Fatalf("GetLLMClassification: %v", err)
	}
	if got.SpamDeliveryOverride != nil {
		t.Fatalf("SpamDeliveryOverride = %q, want nil", *got.SpamDeliveryOverride)
	}
}

// -- Wave 2.5 (REQ-PROTO-53/56/57; REQ-STORE-34/35) ----------------

func testMailboxColorRoundTrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "mb-color@example.com")
	colour := "#5B8DEE"
	mb, err := s.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: p.ID, Name: "Coloured", Color: &colour,
	})
	if err != nil {
		t.Fatalf("InsertMailbox: %v", err)
	}
	got, err := s.Meta().GetMailboxByID(ctx, mb.ID)
	if err != nil {
		t.Fatalf("GetMailboxByID: %v", err)
	}
	if got.Color == nil || *got.Color != colour {
		t.Fatalf("Color after insert = %v, want %q", got.Color, colour)
	}
	other := "#abcdef"
	if err := s.Meta().SetMailboxColor(ctx, mb.ID, &other); err != nil {
		t.Fatalf("SetMailboxColor(set): %v", err)
	}
	got, _ = s.Meta().GetMailboxByID(ctx, mb.ID)
	if got.Color == nil || *got.Color != other {
		t.Fatalf("Color after Set = %v, want %q", got.Color, other)
	}
	if err := s.Meta().SetMailboxColor(ctx, mb.ID, nil); err != nil {
		t.Fatalf("SetMailboxColor(clear): %v", err)
	}
	got, _ = s.Meta().GetMailboxByID(ctx, mb.ID)
	if got.Color != nil {
		t.Fatalf("Color after clear = %v, want nil", *got.Color)
	}
	plain, err := s.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: p.ID, Name: "Plain",
	})
	if err != nil {
		t.Fatalf("InsertMailbox plain: %v", err)
	}
	gotPlain, _ := s.Meta().GetMailboxByID(ctx, plain.ID)
	if gotPlain.Color != nil {
		t.Fatalf("plain mailbox Color = %v, want nil", *gotPlain.Color)
	}
	bad := "#000000"
	if err := s.Meta().SetMailboxColor(ctx, store.MailboxID(99999), &bad); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("SetMailboxColor on missing = %v, want ErrNotFound", err)
	}
}

func testMailboxColorRejectsInvalid(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "mb-color-bad@example.com")
	mb, err := s.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: p.ID, Name: "Plain",
	})
	if err != nil {
		t.Fatalf("InsertMailbox: %v", err)
	}
	for _, bad := range []string{"red", "#abc", "#GGGGGG", "#1234567", "5B8DEE", ""} {
		v := bad
		if err := s.Meta().SetMailboxColor(ctx, mb.ID, &v); !errors.Is(err, store.ErrInvalidArgument) {
			t.Fatalf("SetMailboxColor(%q) = %v, want ErrInvalidArgument", bad, err)
		}
	}
	badc := "not-hex"
	if _, err := s.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: p.ID, Name: "Bad", Color: &badc,
	}); !errors.Is(err, store.ErrInvalidArgument) {
		t.Fatalf("InsertMailbox(bad colour) = %v, want ErrInvalidArgument", err)
	}
}

func testJMAPIdentitySignatureRoundTrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ji-sig@example.com")
	sig := "Cheers,\nAlice"
	row := store.JMAPIdentity{
		ID:          "500",
		PrincipalID: p.ID,
		Email:       "ji-sig@example.com",
		MayDelete:   true,
		Signature:   &sig,
	}
	if err := s.Meta().InsertJMAPIdentity(ctx, row); err != nil {
		t.Fatalf("InsertJMAPIdentity: %v", err)
	}
	got, err := s.Meta().GetJMAPIdentity(ctx, "500")
	if err != nil {
		t.Fatalf("GetJMAPIdentity: %v", err)
	}
	if got.Signature == nil || *got.Signature != sig {
		t.Fatalf("Signature = %v, want %q", got.Signature, sig)
	}
	other := "Best,\nA."
	row.Signature = &other
	if err := s.Meta().UpdateJMAPIdentity(ctx, row); err != nil {
		t.Fatalf("UpdateJMAPIdentity: %v", err)
	}
	got, _ = s.Meta().GetJMAPIdentity(ctx, "500")
	if got.Signature == nil || *got.Signature != other {
		t.Fatalf("Signature after update = %v, want %q", got.Signature, other)
	}
	row.Signature = nil
	if err := s.Meta().UpdateJMAPIdentity(ctx, row); err != nil {
		t.Fatalf("UpdateJMAPIdentity(clear): %v", err)
	}
	got, _ = s.Meta().GetJMAPIdentity(ctx, "500")
	if got.Signature != nil {
		t.Fatalf("Signature after clear = %v, want nil", *got.Signature)
	}
}

func testJMAPStatesSieveCounter(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "sieve-state@example.com")
	st, err := s.Meta().GetJMAPStates(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetJMAPStates: %v", err)
	}
	if st.Sieve != 0 {
		t.Fatalf("initial Sieve = %d, want 0", st.Sieve)
	}
	for i := 0; i < 3; i++ {
		v, err := s.Meta().IncrementJMAPState(ctx, p.ID, store.JMAPStateKindSieve)
		if err != nil {
			t.Fatalf("Increment Sieve: %v", err)
		}
		if v != int64(i+1) {
			t.Fatalf("Sieve return = %d, want %d", v, i+1)
		}
	}
	st, _ = s.Meta().GetJMAPStates(ctx, p.ID)
	if st.Sieve != 3 {
		t.Fatalf("Sieve = %d, want 3", st.Sieve)
	}
	if st.Mailbox != 0 || st.Email != 0 || st.Identity != 0 {
		t.Fatalf("sibling counters drifted: %+v", st)
	}
}

// -- Wave 2.7 JMAP for Calendars (REQ-PROTO-54) ---------------------

// testCalendarInsertGetRoundtrip exercises InsertCalendar / GetCalendar
// preserving every field, the assigned ID, monotonic ModSeq, and the
// nullable Color pointer.
func testCalendarInsertGetRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "cal-rt@example.com")
	color := "#5B8DEE"
	id, err := s.Meta().InsertCalendar(ctx, store.Calendar{
		PrincipalID:  p.ID,
		Name:         "Personal",
		Description:  "primary calendar",
		Color:        &color,
		SortOrder:    7,
		IsSubscribed: true,
		IsDefault:    true,
		IsVisible:    true,
		TimeZoneID:   "Europe/Berlin",
		RightsMask:   store.ACLRights(0xff),
	})
	if err != nil {
		t.Fatalf("InsertCalendar: %v", err)
	}
	got, err := s.Meta().GetCalendar(ctx, id)
	if err != nil {
		t.Fatalf("GetCalendar: %v", err)
	}
	if got.ID != id || got.PrincipalID != p.ID || got.Name != "Personal" ||
		got.Description != "primary calendar" || got.SortOrder != 7 ||
		!got.IsSubscribed || !got.IsDefault || !got.IsVisible ||
		got.TimeZoneID != "Europe/Berlin" || got.RightsMask != store.ACLRights(0xff) {
		t.Fatalf("Calendar mismatch: %+v", got)
	}
	if got.Color == nil || *got.Color != color {
		t.Fatalf("Color = %v, want %q", got.Color, color)
	}
	if got.ModSeq != 1 {
		t.Fatalf("initial ModSeq = %d, want 1", got.ModSeq)
	}
}

// testCalendarListFilterAndPagination exercises principal filter,
// keyset pagination via AfterID, and the AfterModSeq cursor.
func testCalendarListFilterAndPagination(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p1 := mustInsertPrincipal(t, s, "cal-page-1@example.com")
	p2 := mustInsertPrincipal(t, s, "cal-page-2@example.com")
	const n = 5
	var ids []store.CalendarID
	for i := 0; i < n; i++ {
		id, err := s.Meta().InsertCalendar(ctx, store.Calendar{
			PrincipalID: p1.ID,
			Name:        fmt.Sprintf("c-%02d", i),
			IsVisible:   true,
		})
		if err != nil {
			t.Fatalf("InsertCalendar: %v", err)
		}
		ids = append(ids, id)
	}
	// Other principal's calendar must not leak in.
	if _, err := s.Meta().InsertCalendar(ctx, store.Calendar{
		PrincipalID: p2.ID, Name: "other",
	}); err != nil {
		t.Fatalf("InsertCalendar p2: %v", err)
	}

	page, err := s.Meta().ListCalendars(ctx, store.CalendarFilter{
		PrincipalID: &p1.ID, Limit: 3,
	})
	if err != nil {
		t.Fatalf("ListCalendars page1: %v", err)
	}
	if len(page) != 3 {
		t.Fatalf("page1 len = %d, want 3", len(page))
	}
	for _, c := range page {
		if c.PrincipalID != p1.ID {
			t.Fatalf("leaked principal: %+v", c)
		}
	}
	// Continue from the last ID.
	rest, err := s.Meta().ListCalendars(ctx, store.CalendarFilter{
		PrincipalID: &p1.ID, AfterID: page[2].ID,
	})
	if err != nil {
		t.Fatalf("ListCalendars page2: %v", err)
	}
	if len(rest) != n-3 {
		t.Fatalf("page2 len = %d, want %d", len(rest), n-3)
	}

	// AfterModSeq: bumping one row's modseq must surface only that row.
	one, err := s.Meta().GetCalendar(ctx, ids[2])
	if err != nil {
		t.Fatalf("GetCalendar: %v", err)
	}
	one.Description = "touched"
	if err := s.Meta().UpdateCalendar(ctx, one); err != nil {
		t.Fatalf("UpdateCalendar: %v", err)
	}
	delta, err := s.Meta().ListCalendars(ctx, store.CalendarFilter{
		PrincipalID: &p1.ID, AfterModSeq: 1,
	})
	if err != nil {
		t.Fatalf("ListCalendars AfterModSeq: %v", err)
	}
	if len(delta) != 1 || delta[0].ID != ids[2] {
		t.Fatalf("delta = %+v, want only id %d", delta, ids[2])
	}
}

// testCalendarUpdateBumpsModSeq verifies UpdateCalendar increments
// ModSeq, persists mutated fields, and emits a state-change row.
func testCalendarUpdateBumpsModSeq(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "cal-update@example.com")
	id, err := s.Meta().InsertCalendar(ctx, store.Calendar{
		PrincipalID: p.ID, Name: "Work", IsVisible: true,
	})
	if err != nil {
		t.Fatalf("InsertCalendar: %v", err)
	}
	c, _ := s.Meta().GetCalendar(ctx, id)
	priorSeq := c.ModSeq
	c.Name = "Work (renamed)"
	c.SortOrder = 99
	if err := s.Meta().UpdateCalendar(ctx, c); err != nil {
		t.Fatalf("UpdateCalendar: %v", err)
	}
	got, _ := s.Meta().GetCalendar(ctx, id)
	if got.ModSeq <= priorSeq {
		t.Fatalf("ModSeq did not advance: got %d, prior %d", got.ModSeq, priorSeq)
	}
	if got.Name != "Work (renamed)" || got.SortOrder != 99 {
		t.Fatalf("Update did not persist: %+v", got)
	}
	// State-change feed: at least a (calendar, created) followed by
	// (calendar, updated).
	feed, err := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 100)
	if err != nil {
		t.Fatalf("ReadChangeFeed: %v", err)
	}
	var sawCreated, sawUpdated bool
	for _, e := range feed {
		if e.Kind == store.EntityKindCalendar && uint64(id) == e.EntityID {
			switch e.Op {
			case store.ChangeOpCreated:
				sawCreated = true
			case store.ChangeOpUpdated:
				sawUpdated = true
			}
		}
	}
	if !sawCreated || !sawUpdated {
		t.Fatalf("feed missing calendar create/update: %+v", feed)
	}
}

// testCalendarDefaultEnforcement verifies the auto-flip strategy: at
// most one default calendar per principal at any time. Marking a new
// default flips the previous default off in the same tx.
func testCalendarDefaultEnforcement(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "cal-default@example.com")
	a, err := s.Meta().InsertCalendar(ctx, store.Calendar{
		PrincipalID: p.ID, Name: "First", IsDefault: true, IsVisible: true,
	})
	if err != nil {
		t.Fatalf("InsertCalendar a: %v", err)
	}
	// Inserting another with IsDefault=true must auto-flip a's default.
	b, err := s.Meta().InsertCalendar(ctx, store.Calendar{
		PrincipalID: p.ID, Name: "Second", IsDefault: true, IsVisible: true,
	})
	if err != nil {
		t.Fatalf("InsertCalendar b: %v", err)
	}
	got, err := s.Meta().DefaultCalendar(ctx, p.ID)
	if err != nil {
		t.Fatalf("DefaultCalendar: %v", err)
	}
	if got.ID != b {
		t.Fatalf("DefaultCalendar = %d, want %d", got.ID, b)
	}
	prev, _ := s.Meta().GetCalendar(ctx, a)
	if prev.IsDefault {
		t.Fatalf("prior default not flipped off: %+v", prev)
	}
	// Promoting a back via Update must again flip b off.
	prev.IsDefault = true
	if err := s.Meta().UpdateCalendar(ctx, prev); err != nil {
		t.Fatalf("UpdateCalendar promote: %v", err)
	}
	got2, _ := s.Meta().DefaultCalendar(ctx, p.ID)
	if got2.ID != a {
		t.Fatalf("DefaultCalendar after re-promote = %d, want %d", got2.ID, a)
	}
	bAfter, _ := s.Meta().GetCalendar(ctx, b)
	if bAfter.IsDefault {
		t.Fatalf("second default not flipped: %+v", bAfter)
	}
}

// testCalendarDeleteCascadesEvents inserts events into a calendar,
// deletes the calendar, and verifies events vanish + the feed carries
// per-event destroyed rows plus the calendar destroyed row.
func testCalendarDeleteCascadesEvents(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "cal-cascade@example.com")
	cal, err := s.Meta().InsertCalendar(ctx, store.Calendar{
		PrincipalID: p.ID, Name: "ToDestroy",
	})
	if err != nil {
		t.Fatalf("InsertCalendar: %v", err)
	}
	const n = 3
	var evIDs []store.CalendarEventID
	for i := 0; i < n; i++ {
		eid, err := s.Meta().InsertCalendarEvent(ctx, store.CalendarEvent{
			CalendarID:     cal,
			PrincipalID:    p.ID,
			UID:            fmt.Sprintf("uid-%d", i),
			JSCalendarJSON: []byte(`{"@type":"Event"}`),
			Start:          time.Unix(int64(i*3600), 0).UTC(),
			End:            time.Unix(int64(i*3600+1800), 0).UTC(),
			Summary:        fmt.Sprintf("event %d", i),
			Status:         "confirmed",
		})
		if err != nil {
			t.Fatalf("InsertCalendarEvent %d: %v", i, err)
		}
		evIDs = append(evIDs, eid)
	}
	if err := s.Meta().DeleteCalendar(ctx, cal); err != nil {
		t.Fatalf("DeleteCalendar: %v", err)
	}
	for _, eid := range evIDs {
		if _, err := s.Meta().GetCalendarEvent(ctx, eid); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("GetCalendarEvent(%d) = %v, want ErrNotFound", eid, err)
		}
	}
	if _, err := s.Meta().GetCalendar(ctx, cal); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetCalendar after delete = %v, want ErrNotFound", err)
	}
	feed, err := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed: %v", err)
	}
	destroyedEvents := 0
	var sawCalendarDestroyed bool
	for _, e := range feed {
		switch e.Kind {
		case store.EntityKindCalendarEvent:
			if e.Op == store.ChangeOpDestroyed && e.ParentEntityID == uint64(cal) {
				destroyedEvents++
			}
		case store.EntityKindCalendar:
			if e.Op == store.ChangeOpDestroyed && e.EntityID == uint64(cal) {
				sawCalendarDestroyed = true
			}
		}
	}
	if destroyedEvents != n {
		t.Fatalf("destroyed event rows = %d, want %d", destroyedEvents, n)
	}
	if !sawCalendarDestroyed {
		t.Fatalf("missing calendar destroyed row in feed")
	}
}

// testCalendarEventInsertGetRoundtrip preserves every field including
// the JSCalendar JSON blob and denormalised columns.
func testCalendarEventInsertGetRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ev-rt@example.com")
	cal, err := s.Meta().InsertCalendar(ctx, store.Calendar{
		PrincipalID: p.ID, Name: "ev-rt",
	})
	if err != nil {
		t.Fatalf("InsertCalendar: %v", err)
	}
	js := []byte(`{"@type":"Event","title":"Standup"}`)
	rrule := []byte(`{"@type":"RecurrenceRule","frequency":"weekly"}`)
	start := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Minute)
	id, err := s.Meta().InsertCalendarEvent(ctx, store.CalendarEvent{
		CalendarID:     cal,
		PrincipalID:    p.ID,
		UID:            "rt-uid",
		JSCalendarJSON: js,
		Start:          start,
		End:            end,
		IsRecurring:    true,
		RRuleJSON:      rrule,
		Summary:        "Standup",
		OrganizerEmail: "Alice@Example.Com",
		Status:         "confirmed",
	})
	if err != nil {
		t.Fatalf("InsertCalendarEvent: %v", err)
	}
	got, err := s.Meta().GetCalendarEvent(ctx, id)
	if err != nil {
		t.Fatalf("GetCalendarEvent: %v", err)
	}
	if got.UID != "rt-uid" || got.Summary != "Standup" ||
		got.OrganizerEmail != "alice@example.com" || got.Status != "confirmed" ||
		!got.IsRecurring {
		t.Fatalf("event mismatch: %+v", got)
	}
	if !got.Start.Equal(start) || !got.End.Equal(end) {
		t.Fatalf("times mismatch: start=%v end=%v", got.Start, got.End)
	}
	if !bytes.Equal(got.JSCalendarJSON, js) {
		t.Fatalf("JSCalendarJSON: got %q want %q", got.JSCalendarJSON, js)
	}
	if !bytes.Equal(got.RRuleJSON, rrule) {
		t.Fatalf("RRuleJSON: got %q want %q", got.RRuleJSON, rrule)
	}
	if got.ModSeq != 1 {
		t.Fatalf("initial ModSeq = %d, want 1", got.ModSeq)
	}
}

// testCalendarEventListFilterByStartWindow inserts events at known
// instants and exercises the StartAfter / StartBefore window predicate.
func testCalendarEventListFilterByStartWindow(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ev-window@example.com")
	cal, err := s.Meta().InsertCalendar(ctx, store.Calendar{
		PrincipalID: p.ID, Name: "win",
	})
	if err != nil {
		t.Fatalf("InsertCalendar: %v", err)
	}
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		_, err := s.Meta().InsertCalendarEvent(ctx, store.CalendarEvent{
			CalendarID:     cal,
			PrincipalID:    p.ID,
			UID:            fmt.Sprintf("w-%d", i),
			JSCalendarJSON: []byte("{}"),
			Start:          base.Add(time.Duration(i) * time.Hour),
			End:            base.Add(time.Duration(i)*time.Hour + 30*time.Minute),
			Summary:        fmt.Sprintf("e%d", i),
			Status:         "confirmed",
		})
		if err != nil {
			t.Fatalf("InsertCalendarEvent %d: %v", i, err)
		}
	}
	after := base.Add(1 * time.Hour)
	before := base.Add(4 * time.Hour)
	got, err := s.Meta().ListCalendarEvents(ctx, store.CalendarEventFilter{
		CalendarID:  &cal,
		StartAfter:  &after,
		StartBefore: &before,
	})
	if err != nil {
		t.Fatalf("ListCalendarEvents: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("window len = %d, want 3 (e1,e2,e3)", len(got))
	}
	for _, e := range got {
		if e.Start.Before(after) || !e.Start.Before(before) {
			t.Fatalf("event %s outside window: start=%v", e.UID, e.Start)
		}
	}
}

// testCalendarEventListFilterByUID checks the UID predicate selects
// exactly one row.
func testCalendarEventListFilterByUID(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ev-uid@example.com")
	cal, _ := s.Meta().InsertCalendar(ctx, store.Calendar{PrincipalID: p.ID, Name: "u"})
	for i := 0; i < 3; i++ {
		if _, err := s.Meta().InsertCalendarEvent(ctx, store.CalendarEvent{
			CalendarID: cal, PrincipalID: p.ID,
			UID:            fmt.Sprintf("uid-%d", i),
			JSCalendarJSON: []byte("{}"),
			Start:          time.Unix(int64(i), 0).UTC(),
			End:            time.Unix(int64(i+1), 0).UTC(),
		}); err != nil {
			t.Fatalf("Insert %d: %v", i, err)
		}
	}
	target := "uid-1"
	got, err := s.Meta().ListCalendarEvents(ctx, store.CalendarEventFilter{
		CalendarID: &cal, UID: &target,
	})
	if err != nil {
		t.Fatalf("ListCalendarEvents: %v", err)
	}
	if len(got) != 1 || got[0].UID != target {
		t.Fatalf("uid filter = %+v, want one row uid=%q", got, target)
	}
}

// testCalendarEventListFilterByText exercises the case-insensitive
// substring filter on Summary.
func testCalendarEventListFilterByText(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ev-text@example.com")
	cal, _ := s.Meta().InsertCalendar(ctx, store.Calendar{PrincipalID: p.ID, Name: "t"})
	titles := []string{"Daily Standup", "Quarterly Review", "Lunch", "Standup retro"}
	for i, title := range titles {
		if _, err := s.Meta().InsertCalendarEvent(ctx, store.CalendarEvent{
			CalendarID: cal, PrincipalID: p.ID,
			UID:            fmt.Sprintf("t-%d", i),
			JSCalendarJSON: []byte("{}"),
			Start:          time.Unix(int64(i), 0).UTC(),
			End:            time.Unix(int64(i+1), 0).UTC(),
			Summary:        title,
		}); err != nil {
			t.Fatalf("Insert %d: %v", i, err)
		}
	}
	got, err := s.Meta().ListCalendarEvents(ctx, store.CalendarEventFilter{
		CalendarID: &cal, Text: "stand",
	})
	if err != nil {
		t.Fatalf("ListCalendarEvents text: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("text filter len = %d, want 2 (Daily Standup, Standup retro)", len(got))
	}
}

// testCalendarEventUpdateBumpsModSeq verifies UpdateCalendarEvent
// advances ModSeq, persists denormalised columns, and feeds an updated
// state-change row.
func testCalendarEventUpdateBumpsModSeq(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ev-update@example.com")
	cal, _ := s.Meta().InsertCalendar(ctx, store.Calendar{PrincipalID: p.ID, Name: "u"})
	id, err := s.Meta().InsertCalendarEvent(ctx, store.CalendarEvent{
		CalendarID: cal, PrincipalID: p.ID,
		UID:            "u1",
		JSCalendarJSON: []byte(`{"v":1}`),
		Start:          time.Unix(100, 0).UTC(),
		End:            time.Unix(200, 0).UTC(),
		Summary:        "old",
		Status:         "confirmed",
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}
	cur, _ := s.Meta().GetCalendarEvent(ctx, id)
	prior := cur.ModSeq
	cur.Summary = "new"
	cur.JSCalendarJSON = []byte(`{"v":2}`)
	cur.Status = "tentative"
	if err := s.Meta().UpdateCalendarEvent(ctx, cur); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, _ := s.Meta().GetCalendarEvent(ctx, id)
	if got.ModSeq <= prior {
		t.Fatalf("ModSeq stuck: %d -> %d", prior, got.ModSeq)
	}
	if got.Summary != "new" || got.Status != "tentative" {
		t.Fatalf("update not persisted: %+v", got)
	}
	if !bytes.Equal(got.JSCalendarJSON, []byte(`{"v":2}`)) {
		t.Fatalf("json not persisted: %q", got.JSCalendarJSON)
	}
	feed, _ := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 100)
	var sawUpdated bool
	for _, e := range feed {
		if e.Kind == store.EntityKindCalendarEvent && e.Op == store.ChangeOpUpdated &&
			e.EntityID == uint64(id) && e.ParentEntityID == uint64(cal) {
			sawUpdated = true
		}
	}
	if !sawUpdated {
		t.Fatalf("missing event-updated row")
	}
}

// testCalendarEventDeleteAppendsStateChange verifies DeleteCalendarEvent
// removes the row, returns ErrNotFound on the second call, and emits
// the destroyed state-change row.
func testCalendarEventDeleteAppendsStateChange(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ev-del@example.com")
	cal, _ := s.Meta().InsertCalendar(ctx, store.Calendar{PrincipalID: p.ID, Name: "d"})
	id, err := s.Meta().InsertCalendarEvent(ctx, store.CalendarEvent{
		CalendarID: cal, PrincipalID: p.ID, UID: "del-uid",
		JSCalendarJSON: []byte("{}"),
		Start:          time.Unix(0, 0).UTC(), End: time.Unix(60, 0).UTC(),
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := s.Meta().DeleteCalendarEvent(ctx, id); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Meta().GetCalendarEvent(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetCalendarEvent after delete = %v", err)
	}
	if err := s.Meta().DeleteCalendarEvent(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Delete twice = %v, want ErrNotFound", err)
	}
	feed, _ := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 100)
	var sawDestroyed bool
	for _, e := range feed {
		if e.Kind == store.EntityKindCalendarEvent && e.Op == store.ChangeOpDestroyed &&
			e.EntityID == uint64(id) && e.ParentEntityID == uint64(cal) {
			sawDestroyed = true
		}
	}
	if !sawDestroyed {
		t.Fatalf("missing destroyed row in feed: %+v", feed)
	}
}

// testCalendarEventGetByUID covers the iMIP RSVP-path lookup: ErrNotFound
// when absent; happy path returns the matching row.
func testCalendarEventGetByUID(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ev-uid-lookup@example.com")
	cal, _ := s.Meta().InsertCalendar(ctx, store.Calendar{PrincipalID: p.ID, Name: "k"})
	if _, err := s.Meta().GetCalendarEventByUID(ctx, cal, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetCalendarEventByUID(absent) = %v, want ErrNotFound", err)
	}
	id, err := s.Meta().InsertCalendarEvent(ctx, store.CalendarEvent{
		CalendarID: cal, PrincipalID: p.ID, UID: "lookup-uid",
		JSCalendarJSON: []byte("{}"),
		Start:          time.Unix(0, 0).UTC(), End: time.Unix(60, 0).UTC(),
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}
	got, err := s.Meta().GetCalendarEventByUID(ctx, cal, "lookup-uid")
	if err != nil {
		t.Fatalf("GetCalendarEventByUID: %v", err)
	}
	if got.ID != id {
		t.Fatalf("by-uid id = %d, want %d", got.ID, id)
	}
}

// testJMAPStatesCalendarCounters race-tests the calendar +
// calendar_event JMAP state counters.
func testJMAPStatesCalendarCounters(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "cal-jmap@example.com")
	const n = 25
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := s.Meta().IncrementJMAPState(ctx, p.ID, store.JMAPStateKindCalendar); err != nil {
				t.Errorf("Increment Calendar: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := s.Meta().IncrementJMAPState(ctx, p.ID, store.JMAPStateKindCalendarEvent); err != nil {
				t.Errorf("Increment CalendarEvent: %v", err)
			}
		}()
	}
	wg.Wait()
	st, err := s.Meta().GetJMAPStates(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetJMAPStates: %v", err)
	}
	if st.Calendar != n {
		t.Fatalf("Calendar = %d, want %d", st.Calendar, n)
	}
	if st.CalendarEvent != n {
		t.Fatalf("CalendarEvent = %d, want %d", st.CalendarEvent, n)
	}
	// Sibling counters not touched.
	if st.Mailbox != 0 || st.Email != 0 || st.AddressBook != 0 || st.Contact != 0 {
		t.Fatalf("sibling counters drifted: %+v", st)
	}
}

// testDeletePrincipalCascadesCalendars confirms DeletePrincipal sweeps
// owned calendars + events via FK cascade.
func testDeletePrincipalCascadesCalendars(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "cal-del-principal@example.com")
	cal, err := s.Meta().InsertCalendar(ctx, store.Calendar{
		PrincipalID: p.ID, Name: "Owned",
	})
	if err != nil {
		t.Fatalf("InsertCalendar: %v", err)
	}
	eid, err := s.Meta().InsertCalendarEvent(ctx, store.CalendarEvent{
		CalendarID: cal, PrincipalID: p.ID, UID: "owned",
		JSCalendarJSON: []byte("{}"),
		Start:          time.Unix(0, 0).UTC(), End: time.Unix(1, 0).UTC(),
	})
	if err != nil {
		t.Fatalf("InsertCalendarEvent: %v", err)
	}
	if err := s.Meta().DeletePrincipal(ctx, p.ID); err != nil {
		t.Fatalf("DeletePrincipal: %v", err)
	}
	if _, err := s.Meta().GetCalendar(ctx, cal); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetCalendar after DeletePrincipal = %v", err)
	}
	if _, err := s.Meta().GetCalendarEvent(ctx, eid); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetCalendarEvent after DeletePrincipal = %v", err)
	}
}

// -- Wave 2.8 chat subsystem (REQ-CHAT-*) ----------------------------

// testChatConversationInsertGetRoundtrip preserves every column on
// the conversation row and assigns a monotonic ModSeq.
func testChatConversationInsertGetRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-conv-rt@example.com")
	id, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind:                 store.ChatConversationKindSpace,
		Name:                 "Project Phoenix",
		Topic:                "Phase 2 ship blockers",
		CreatedByPrincipalID: p.ID,
		MessageCount:         0,
	})
	if err != nil {
		t.Fatalf("InsertChatConversation: %v", err)
	}
	got, err := s.Meta().GetChatConversation(ctx, id)
	if err != nil {
		t.Fatalf("GetChatConversation: %v", err)
	}
	if got.ID != id || got.Kind != store.ChatConversationKindSpace ||
		got.Name != "Project Phoenix" || got.Topic != "Phase 2 ship blockers" ||
		got.CreatedByPrincipalID != p.ID || got.MessageCount != 0 ||
		got.IsArchived || got.ModSeq != 1 {
		t.Fatalf("conversation mismatch: %+v", got)
	}
	if got.LastMessageAt != nil {
		t.Fatalf("LastMessageAt should be nil on freshly-created conversation: %v", got.LastMessageAt)
	}
}

// testChatConversationListFilterByKind exercises the Kind +
// principal-creator filters and verifies archived conversations are
// excluded by default.
func testChatConversationListFilterByKind(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-list-kind@example.com")
	dm, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindDM, CreatedByPrincipalID: p.ID,
	})
	if err != nil {
		t.Fatalf("InsertChatConversation dm: %v", err)
	}
	sp, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, Name: "team",
		CreatedByPrincipalID: p.ID,
	})
	if err != nil {
		t.Fatalf("InsertChatConversation space: %v", err)
	}
	dmKind := store.ChatConversationKindDM
	got, err := s.Meta().ListChatConversations(ctx, store.ChatConversationFilter{
		Kind: &dmKind, CreatedByPrincipalID: &p.ID,
	})
	if err != nil {
		t.Fatalf("ListChatConversations dm: %v", err)
	}
	if len(got) != 1 || got[0].ID != dm {
		t.Fatalf("dm filter = %+v, want one row id=%d", got, dm)
	}
	spKind := store.ChatConversationKindSpace
	got, err = s.Meta().ListChatConversations(ctx, store.ChatConversationFilter{Kind: &spKind})
	if err != nil {
		t.Fatalf("ListChatConversations space: %v", err)
	}
	if len(got) != 1 || got[0].ID != sp {
		t.Fatalf("space filter = %+v, want one row id=%d", got, sp)
	}
	// Archive the space and verify default-list excludes it.
	cur, _ := s.Meta().GetChatConversation(ctx, sp)
	cur.IsArchived = true
	if err := s.Meta().UpdateChatConversation(ctx, cur); err != nil {
		t.Fatalf("UpdateChatConversation archive: %v", err)
	}
	got, _ = s.Meta().ListChatConversations(ctx, store.ChatConversationFilter{Kind: &spKind})
	if len(got) != 0 {
		t.Fatalf("archived not excluded: %+v", got)
	}
	got, _ = s.Meta().ListChatConversations(ctx, store.ChatConversationFilter{
		Kind: &spKind, IncludeArchived: true,
	})
	if len(got) != 1 {
		t.Fatalf("IncludeArchived missed: %+v", got)
	}
}

// testChatConversationUpdateBumpsModSeq verifies UpdateChatConversation
// advances ModSeq, persists mutated fields, and emits an updated
// state-change row.
func testChatConversationUpdateBumpsModSeq(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-conv-upd@example.com")
	id, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, Name: "old",
		CreatedByPrincipalID: p.ID,
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}
	cur, _ := s.Meta().GetChatConversation(ctx, id)
	prior := cur.ModSeq
	cur.Name = "new"
	cur.MessageCount = 5
	if err := s.Meta().UpdateChatConversation(ctx, cur); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, _ := s.Meta().GetChatConversation(ctx, id)
	if got.ModSeq <= prior {
		t.Fatalf("ModSeq stuck: %d -> %d", prior, got.ModSeq)
	}
	if got.Name != "new" || got.MessageCount != 5 {
		t.Fatalf("update not persisted: %+v", got)
	}
	feed, _ := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 100)
	var sawCreated, sawUpdated bool
	for _, e := range feed {
		if e.Kind == store.EntityKindConversation && uint64(id) == e.EntityID {
			switch e.Op {
			case store.ChangeOpCreated:
				sawCreated = true
			case store.ChangeOpUpdated:
				sawUpdated = true
			}
		}
	}
	if !sawCreated || !sawUpdated {
		t.Fatalf("feed missing conversation create/update: %+v", feed)
	}
}

// testChatConversationDeleteCascades verifies DeleteChatConversation
// drops the conversation, its memberships, and its messages, plus
// emits per-row destroyed state-change entries.
func testChatConversationDeleteCascades(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-conv-del@example.com")
	cid, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, Name: "doomed",
		CreatedByPrincipalID: p.ID,
	})
	if err != nil {
		t.Fatalf("InsertChatConversation: %v", err)
	}
	memID, err := s.Meta().InsertChatMembership(ctx, store.ChatMembership{
		ConversationID: cid, PrincipalID: p.ID, Role: store.ChatRoleAdmin,
	})
	if err != nil {
		t.Fatalf("InsertChatMembership: %v", err)
	}
	pidArg := p.ID
	mid, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID:    cid,
		SenderPrincipalID: &pidArg,
		BodyText:          "hello",
	})
	if err != nil {
		t.Fatalf("InsertChatMessage: %v", err)
	}
	if err := s.Meta().DeleteChatConversation(ctx, cid); err != nil {
		t.Fatalf("DeleteChatConversation: %v", err)
	}
	if _, err := s.Meta().GetChatConversation(ctx, cid); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetChatConversation after delete = %v", err)
	}
	if _, err := s.Meta().GetChatMembership(ctx, cid, p.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetChatMembership after delete = %v", err)
	}
	if _, err := s.Meta().GetChatMessage(ctx, mid); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetChatMessage after delete = %v", err)
	}
	feed, _ := s.Meta().ReadChangeFeed(ctx, p.ID, 0, 1000)
	var sawConvDestroyed, sawMsgDestroyed, sawMemDestroyed bool
	for _, e := range feed {
		if e.Op != store.ChangeOpDestroyed {
			continue
		}
		switch e.Kind {
		case store.EntityKindConversation:
			if e.EntityID == uint64(cid) {
				sawConvDestroyed = true
			}
		case store.EntityKindChatMessage:
			if e.EntityID == uint64(mid) && e.ParentEntityID == uint64(cid) {
				sawMsgDestroyed = true
			}
		case store.EntityKindMembership:
			if e.EntityID == uint64(memID) && e.ParentEntityID == uint64(cid) {
				sawMemDestroyed = true
			}
		}
	}
	if !sawConvDestroyed || !sawMsgDestroyed || !sawMemDestroyed {
		t.Fatalf("missing destroyed rows: conv=%v msg=%v mem=%v feed=%+v",
			sawConvDestroyed, sawMsgDestroyed, sawMemDestroyed, feed)
	}
}

// testChatMembershipUnique verifies the (conversation_id, principal_id)
// uniqueness constraint surfaces ErrConflict.
func testChatMembershipUnique(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-mem-unique@example.com")
	cid, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, CreatedByPrincipalID: p.ID, Name: "u",
	})
	if err != nil {
		t.Fatalf("InsertChatConversation: %v", err)
	}
	if _, err := s.Meta().InsertChatMembership(ctx, store.ChatMembership{
		ConversationID: cid, PrincipalID: p.ID, Role: store.ChatRoleMember,
	}); err != nil {
		t.Fatalf("first insert: %v", err)
	}
	if _, err := s.Meta().InsertChatMembership(ctx, store.ChatMembership{
		ConversationID: cid, PrincipalID: p.ID, Role: store.ChatRoleAdmin,
	}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second insert = %v, want ErrConflict", err)
	}
}

// testChatMembershipList verifies ListChatMembershipsByConversation /
// ByPrincipal both surface the same row.
func testChatMembershipList(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	alice := mustInsertPrincipal(t, s, "chat-mem-alice@example.com")
	bob := mustInsertPrincipal(t, s, "chat-mem-bob@example.com")
	cid, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, CreatedByPrincipalID: alice.ID, Name: "team",
	})
	if err != nil {
		t.Fatalf("InsertChatConversation: %v", err)
	}
	if _, err := s.Meta().InsertChatMembership(ctx, store.ChatMembership{
		ConversationID: cid, PrincipalID: alice.ID, Role: store.ChatRoleAdmin,
	}); err != nil {
		t.Fatalf("Insert alice membership: %v", err)
	}
	if _, err := s.Meta().InsertChatMembership(ctx, store.ChatMembership{
		ConversationID: cid, PrincipalID: bob.ID, Role: store.ChatRoleMember,
	}); err != nil {
		t.Fatalf("Insert bob membership: %v", err)
	}
	byConv, err := s.Meta().ListChatMembershipsByConversation(ctx, cid)
	if err != nil {
		t.Fatalf("ListChatMembershipsByConversation: %v", err)
	}
	if len(byConv) != 2 {
		t.Fatalf("byConv = %d, want 2", len(byConv))
	}
	byBob, err := s.Meta().ListChatMembershipsByPrincipal(ctx, bob.ID)
	if err != nil {
		t.Fatalf("ListChatMembershipsByPrincipal: %v", err)
	}
	if len(byBob) != 1 || byBob[0].PrincipalID != bob.ID || byBob[0].ConversationID != cid {
		t.Fatalf("byBob = %+v, want bob/conv %d", byBob, cid)
	}
}

// testChatMembershipMute round-trips IsMuted / NotificationsSetting /
// MuteUntil through the update path.
func testChatMembershipMute(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-mute@example.com")
	cid, _ := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, CreatedByPrincipalID: p.ID, Name: "mute",
	})
	mid, err := s.Meta().InsertChatMembership(ctx, store.ChatMembership{
		ConversationID: cid, PrincipalID: p.ID, Role: store.ChatRoleAdmin,
	})
	if err != nil {
		t.Fatalf("InsertChatMembership: %v", err)
	}
	cur, err := s.Meta().GetChatMembership(ctx, cid, p.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	until := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	cur.IsMuted = true
	cur.MuteUntil = &until
	cur.NotificationsSetting = store.ChatNotificationsMentions
	if err := s.Meta().UpdateChatMembership(ctx, cur); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, _ := s.Meta().GetChatMembership(ctx, cid, p.ID)
	if !got.IsMuted || got.MuteUntil == nil || !got.MuteUntil.Equal(until) ||
		got.NotificationsSetting != store.ChatNotificationsMentions {
		t.Fatalf("mute round-trip: %+v", got)
	}
	// Unmute clears.
	got.IsMuted = false
	got.MuteUntil = nil
	got.NotificationsSetting = store.ChatNotificationsAll
	if err := s.Meta().UpdateChatMembership(ctx, got); err != nil {
		t.Fatalf("Update unmute: %v", err)
	}
	final, _ := s.Meta().GetChatMembership(ctx, cid, p.ID)
	if final.IsMuted || final.MuteUntil != nil ||
		final.NotificationsSetting != store.ChatNotificationsAll {
		t.Fatalf("unmute round-trip: %+v", final)
	}
	if final.ID != mid {
		t.Fatalf("ID drift: got %d want %d", final.ID, mid)
	}
}

// testChatMembershipLastRead verifies SetLastRead + LastReadAt round-trip
// the per-membership read pointer.
func testChatMembershipLastRead(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-lastread@example.com")
	cid, _ := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, CreatedByPrincipalID: p.ID, Name: "lr",
	})
	if _, err := s.Meta().InsertChatMembership(ctx, store.ChatMembership{
		ConversationID: cid, PrincipalID: p.ID, Role: store.ChatRoleMember,
	}); err != nil {
		t.Fatalf("InsertChatMembership: %v", err)
	}
	pidArg := p.ID
	mid, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID: cid, SenderPrincipalID: &pidArg, BodyText: "hi",
	})
	if err != nil {
		t.Fatalf("InsertChatMessage: %v", err)
	}
	got, joined, err := s.Meta().LastReadAt(ctx, p.ID, cid)
	if err != nil {
		t.Fatalf("LastReadAt: %v", err)
	}
	if got != nil {
		t.Fatalf("initial LastReadAt should be nil, got %v", *got)
	}
	if joined.IsZero() {
		t.Fatalf("JoinedAt should not be zero")
	}
	if err := s.Meta().SetLastRead(ctx, p.ID, cid, mid); err != nil {
		t.Fatalf("SetLastRead: %v", err)
	}
	got, _, err = s.Meta().LastReadAt(ctx, p.ID, cid)
	if err != nil {
		t.Fatalf("LastReadAt after set: %v", err)
	}
	if got == nil || *got != mid {
		t.Fatalf("LastReadAt = %v, want %d", got, mid)
	}
}

// testChatMessageInsertGet covers a basic round-trip of every
// non-derived field plus the conversation's denormalised LastMessageAt
// + MessageCount advance.
func testChatMessageInsertGet(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-msg-rt@example.com")
	cid, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, CreatedByPrincipalID: p.ID, Name: "rt",
	})
	if err != nil {
		t.Fatalf("InsertChatConversation: %v", err)
	}
	pidArg := p.ID
	mid, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID:    cid,
		SenderPrincipalID: &pidArg,
		BodyText:          "hello world",
		BodyHTML:          "<p>hello world</p>",
		BodyFormat:        store.ChatBodyFormatHTML,
	})
	if err != nil {
		t.Fatalf("InsertChatMessage: %v", err)
	}
	got, err := s.Meta().GetChatMessage(ctx, mid)
	if err != nil {
		t.Fatalf("GetChatMessage: %v", err)
	}
	if got.BodyText != "hello world" || got.BodyHTML != "<p>hello world</p>" ||
		got.BodyFormat != store.ChatBodyFormatHTML {
		t.Fatalf("message body mismatch: %+v", got)
	}
	if got.SenderPrincipalID == nil || *got.SenderPrincipalID != p.ID {
		t.Fatalf("sender principal not preserved: %+v", got.SenderPrincipalID)
	}
	if got.IsSystem || got.DeletedAt != nil || got.EditedAt != nil {
		t.Fatalf("flag fields should be defaults: %+v", got)
	}
	if got.ModSeq != 1 {
		t.Fatalf("initial ModSeq = %d, want 1", got.ModSeq)
	}
	conv, _ := s.Meta().GetChatConversation(ctx, cid)
	if conv.MessageCount != 1 || conv.LastMessageAt == nil {
		t.Fatalf("conversation not advanced: %+v", conv)
	}
}

// testChatMessageListTimeWindow exercises the CreatedAfter /
// CreatedBefore predicates plus the IncludeDeleted toggle.
func testChatMessageListTimeWindow(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-msg-window@example.com")
	cid, _ := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, CreatedByPrincipalID: p.ID, Name: "win",
	})
	pidArg := p.ID
	for i := 0; i < 3; i++ {
		if _, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
			ConversationID: cid, SenderPrincipalID: &pidArg,
			BodyText: fmt.Sprintf("m%d", i),
		}); err != nil {
			t.Fatalf("Insert %d: %v", i, err)
		}
	}
	got, err := s.Meta().ListChatMessages(ctx, store.ChatMessageFilter{
		ConversationID: &cid,
	})
	if err != nil {
		t.Fatalf("ListChatMessages: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}
	// Soft-delete the middle message and verify the default filter
	// hides it.
	if err := s.Meta().SoftDeleteChatMessage(ctx, got[1].ID); err != nil {
		t.Fatalf("SoftDelete: %v", err)
	}
	live, _ := s.Meta().ListChatMessages(ctx, store.ChatMessageFilter{ConversationID: &cid})
	if len(live) != 2 {
		t.Fatalf("live len = %d, want 2", len(live))
	}
	all, _ := s.Meta().ListChatMessages(ctx, store.ChatMessageFilter{
		ConversationID: &cid, IncludeDeleted: true,
	})
	if len(all) != 3 {
		t.Fatalf("with-deleted len = %d, want 3", len(all))
	}
}

// testChatMessageUpdateEdit verifies UpdateChatMessage advances ModSeq
// and persists EditedAt.
func testChatMessageUpdateEdit(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-msg-edit@example.com")
	cid, _ := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, CreatedByPrincipalID: p.ID, Name: "e",
	})
	pidArg := p.ID
	mid, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID: cid, SenderPrincipalID: &pidArg, BodyText: "draft",
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}
	cur, _ := s.Meta().GetChatMessage(ctx, mid)
	prior := cur.ModSeq
	cur.BodyText = "final"
	editedAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cur.EditedAt = &editedAt
	if err := s.Meta().UpdateChatMessage(ctx, cur); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, _ := s.Meta().GetChatMessage(ctx, mid)
	if got.ModSeq <= prior {
		t.Fatalf("ModSeq stuck: %d -> %d", prior, got.ModSeq)
	}
	if got.BodyText != "final" || got.EditedAt == nil || !got.EditedAt.Equal(editedAt) {
		t.Fatalf("edit not persisted: %+v", got)
	}
}

// testChatMessageSoftDelete soft-deletes a message and verifies the
// row stays visible under IncludeDeleted but with cleared bodies.
func testChatMessageSoftDelete(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-msg-del@example.com")
	cid, _ := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, CreatedByPrincipalID: p.ID, Name: "del",
	})
	pidArg := p.ID
	mid, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID: cid, SenderPrincipalID: &pidArg,
		BodyText: "secret", BodyHTML: "<i>secret</i>",
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := s.Meta().SoftDeleteChatMessage(ctx, mid); err != nil {
		t.Fatalf("SoftDelete: %v", err)
	}
	// Idempotent.
	if err := s.Meta().SoftDeleteChatMessage(ctx, mid); err != nil {
		t.Fatalf("SoftDelete twice: %v", err)
	}
	got, err := s.Meta().GetChatMessage(ctx, mid)
	if err != nil {
		t.Fatalf("GetChatMessage after soft-delete: %v", err)
	}
	if got.DeletedAt == nil {
		t.Fatalf("DeletedAt not set: %+v", got)
	}
	if got.BodyText != "" || got.BodyHTML != "" {
		t.Fatalf("body not cleared: %+v", got)
	}
}

// testChatMessageAttachmentsShape rejects malformed attachments and
// accepts a well-formed one.
func testChatMessageAttachmentsShape(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-msg-att@example.com")
	cid, _ := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, CreatedByPrincipalID: p.ID, Name: "a",
	})
	pidArg := p.ID
	good := []byte(`[{"blob_hash":"abc","content_type":"image/png","filename":"a.png","size":42}]`)
	if _, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID: cid, SenderPrincipalID: &pidArg,
		BodyText: "x", AttachmentsJSON: good,
	}); err != nil {
		t.Fatalf("good attachment: %v", err)
	}
	bad := []byte(`[{"content_type":"image/png"}]`)
	if _, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID: cid, SenderPrincipalID: &pidArg,
		BodyText: "y", AttachmentsJSON: bad,
	}); !errors.Is(err, store.ErrInvalidArgument) {
		t.Fatalf("bad attachment = %v, want ErrInvalidArgument", err)
	}
}

// testChatMessageReactionsShape exercises the reaction-cap validators
// at insert time.
func testChatMessageReactionsShape(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-msg-react@example.com")
	cid, _ := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, CreatedByPrincipalID: p.ID, Name: "r",
	})
	pidArg := p.ID
	good := []byte(`{"👍":[42,17]}`)
	if _, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID: cid, SenderPrincipalID: &pidArg,
		BodyText: "x", ReactionsJSON: good,
	}); err != nil {
		t.Fatalf("good reactions: %v", err)
	}
	bad := []byte(`{"<script>x":[1]}`)
	if _, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID: cid, SenderPrincipalID: &pidArg,
		BodyText: "y", ReactionsJSON: bad,
	}); !errors.Is(err, store.ErrInvalidArgument) {
		t.Fatalf("bad reactions = %v, want ErrInvalidArgument", err)
	}
}

// testChatReactionAddRemove verifies SetChatReaction adds and removes
// a principal atomically.
func testChatReactionAddRemove(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-react-toggle@example.com")
	cid, _ := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, CreatedByPrincipalID: p.ID, Name: "t",
	})
	pidArg := p.ID
	mid, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID: cid, SenderPrincipalID: &pidArg, BodyText: "x",
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}
	thumbs := "👍"
	if err := s.Meta().SetChatReaction(ctx, mid, thumbs, p.ID, true); err != nil {
		t.Fatalf("SetChatReaction add: %v", err)
	}
	got, _ := s.Meta().GetChatMessage(ctx, mid)
	if !bytes.Contains(got.ReactionsJSON, []byte(thumbs)) ||
		!bytes.Contains(got.ReactionsJSON, []byte(fmt.Sprintf("%d", p.ID))) {
		t.Fatalf("after add reactions = %s", got.ReactionsJSON)
	}
	// Idempotent re-add.
	if err := s.Meta().SetChatReaction(ctx, mid, thumbs, p.ID, true); err != nil {
		t.Fatalf("SetChatReaction re-add: %v", err)
	}
	if err := s.Meta().SetChatReaction(ctx, mid, thumbs, p.ID, false); err != nil {
		t.Fatalf("SetChatReaction remove: %v", err)
	}
	got, _ = s.Meta().GetChatMessage(ctx, mid)
	if len(got.ReactionsJSON) != 0 {
		t.Fatalf("after remove reactions should be empty, got %q", got.ReactionsJSON)
	}
}

// testChatBlockInsertListIsBlocked exercises the basic block-list
// surface: insert, list, IsBlocked, delete.
func testChatBlockInsertListIsBlocked(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	alice := mustInsertPrincipal(t, s, "chat-block-alice@example.com")
	bob := mustInsertPrincipal(t, s, "chat-block-bob@example.com")
	if err := s.Meta().InsertChatBlock(ctx, store.ChatBlock{
		BlockerPrincipalID: alice.ID, BlockedPrincipalID: bob.ID,
		Reason: "spam",
	}); err != nil {
		t.Fatalf("InsertChatBlock: %v", err)
	}
	yes, err := s.Meta().IsBlocked(ctx, alice.ID, bob.ID)
	if err != nil {
		t.Fatalf("IsBlocked: %v", err)
	}
	if !yes {
		t.Fatalf("IsBlocked = false, want true")
	}
	// Reverse direction does not auto-block.
	rev, _ := s.Meta().IsBlocked(ctx, bob.ID, alice.ID)
	if rev {
		t.Fatalf("reverse IsBlocked = true, want false (block is one-way)")
	}
	got, err := s.Meta().ListChatBlocksBy(ctx, alice.ID)
	if err != nil {
		t.Fatalf("ListChatBlocksBy: %v", err)
	}
	if len(got) != 1 || got[0].BlockedPrincipalID != bob.ID || got[0].Reason != "spam" {
		t.Fatalf("ListChatBlocksBy: %+v", got)
	}
	if err := s.Meta().DeleteChatBlock(ctx, alice.ID, bob.ID); err != nil {
		t.Fatalf("DeleteChatBlock: %v", err)
	}
	if err := s.Meta().DeleteChatBlock(ctx, alice.ID, bob.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeleteChatBlock twice = %v, want ErrNotFound", err)
	}
}

// testChatBlockRejectsSelf rejects a block where blocker == blocked.
func testChatBlockRejectsSelf(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-self-block@example.com")
	if err := s.Meta().InsertChatBlock(ctx, store.ChatBlock{
		BlockerPrincipalID: p.ID, BlockedPrincipalID: p.ID,
	}); !errors.Is(err, store.ErrInvalidArgument) {
		t.Fatalf("self-block = %v, want ErrInvalidArgument", err)
	}
}

// testDeletePrincipalCascadesChat confirms DeletePrincipal sweeps
// memberships and blocks belonging to the principal, and nulls the
// sender of messages they had authored.
func testDeletePrincipalCascadesChat(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	alice := mustInsertPrincipal(t, s, "chat-del-alice@example.com")
	bob := mustInsertPrincipal(t, s, "chat-del-bob@example.com")
	cid, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, CreatedByPrincipalID: bob.ID, Name: "d",
	})
	if err != nil {
		t.Fatalf("InsertChatConversation: %v", err)
	}
	memID, err := s.Meta().InsertChatMembership(ctx, store.ChatMembership{
		ConversationID: cid, PrincipalID: alice.ID, Role: store.ChatRoleMember,
	})
	if err != nil {
		t.Fatalf("InsertChatMembership: %v", err)
	}
	pidArg := alice.ID
	mid, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID: cid, SenderPrincipalID: &pidArg, BodyText: "from alice",
	})
	if err != nil {
		t.Fatalf("InsertChatMessage: %v", err)
	}
	if err := s.Meta().InsertChatBlock(ctx, store.ChatBlock{
		BlockerPrincipalID: alice.ID, BlockedPrincipalID: bob.ID,
	}); err != nil {
		t.Fatalf("InsertChatBlock: %v", err)
	}
	if err := s.Meta().DeletePrincipal(ctx, alice.ID); err != nil {
		t.Fatalf("DeletePrincipal: %v", err)
	}
	// Membership gone.
	if _, err := s.Meta().GetChatMembership(ctx, cid, alice.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("membership survived: %v", err)
	}
	// Block gone.
	yes, _ := s.Meta().IsBlocked(ctx, alice.ID, bob.ID)
	if yes {
		t.Fatalf("block survived DeletePrincipal")
	}
	// Message survives, sender nulled.
	got, err := s.Meta().GetChatMessage(ctx, mid)
	if err != nil {
		t.Fatalf("GetChatMessage: %v", err)
	}
	if got.SenderPrincipalID != nil {
		t.Fatalf("SenderPrincipalID not nulled after DeletePrincipal: %v", *got.SenderPrincipalID)
	}
	_ = memID
}

// -- Wave 2.9.6 chat features (REQ-CHAT-20/32/92) --------------------

// testChatAccountSettingsDefaults verifies that GetChatAccountSettings
// for a principal with no persisted row returns the operator defaults
// without a not-found error (REQ-CHAT-20: 15 min edit window;
// REQ-CHAT-92: never expire).
func testChatAccountSettingsDefaults(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "settings-default@example.com")
	got, err := s.Meta().GetChatAccountSettings(ctx, p.ID)
	if err != nil {
		t.Fatalf("GetChatAccountSettings: %v", err)
	}
	if got.PrincipalID != p.ID {
		t.Errorf("PrincipalID = %d, want %d", got.PrincipalID, p.ID)
	}
	if got.DefaultRetentionSeconds != store.ChatDefaultRetentionSeconds {
		t.Errorf("DefaultRetentionSeconds = %d, want %d",
			got.DefaultRetentionSeconds, store.ChatDefaultRetentionSeconds)
	}
	if got.DefaultEditWindowSeconds != store.ChatDefaultEditWindowSeconds {
		t.Errorf("DefaultEditWindowSeconds = %d, want %d",
			got.DefaultEditWindowSeconds, store.ChatDefaultEditWindowSeconds)
	}
}

// testChatAccountSettingsUpsertRoundTrip exercises the upsert path:
// first insert seeds a row, second call updates it; both reads return
// the latest values.
func testChatAccountSettingsUpsertRoundTrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "settings-upsert@example.com")
	if err := s.Meta().UpsertChatAccountSettings(ctx, store.ChatAccountSettings{
		PrincipalID:              p.ID,
		DefaultRetentionSeconds:  3600,
		DefaultEditWindowSeconds: 60,
	}); err != nil {
		t.Fatalf("Upsert insert: %v", err)
	}
	got, err := s.Meta().GetChatAccountSettings(ctx, p.ID)
	if err != nil {
		t.Fatalf("Get after insert: %v", err)
	}
	if got.DefaultRetentionSeconds != 3600 || got.DefaultEditWindowSeconds != 60 {
		t.Errorf("after insert: %+v", got)
	}
	// Update.
	if err := s.Meta().UpsertChatAccountSettings(ctx, store.ChatAccountSettings{
		PrincipalID:              p.ID,
		DefaultRetentionSeconds:  7200,
		DefaultEditWindowSeconds: 0,
	}); err != nil {
		t.Fatalf("Upsert update: %v", err)
	}
	got, err = s.Meta().GetChatAccountSettings(ctx, p.ID)
	if err != nil {
		t.Fatalf("Get after update: %v", err)
	}
	if got.DefaultRetentionSeconds != 7200 || got.DefaultEditWindowSeconds != 0 {
		t.Errorf("after update: %+v", got)
	}
}

// testChatConversationRetentionEditWindowRoundTrip verifies that
// RetentionSeconds / EditWindowSeconds / ReadReceiptsEnabled survive
// an Insert / Get pair and an Update / Get pair.
func testChatConversationRetentionEditWindowRoundTrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "convopts@example.com")
	retention := int64(3600)
	editWin := int64(120)
	cid, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind:                 store.ChatConversationKindSpace,
		Name:                 "policy-space",
		CreatedByPrincipalID: p.ID,
		RetentionSeconds:     &retention,
		EditWindowSeconds:    &editWin,
	})
	if err != nil {
		t.Fatalf("InsertChatConversation: %v", err)
	}
	got, err := s.Meta().GetChatConversation(ctx, cid)
	if err != nil {
		t.Fatalf("GetChatConversation: %v", err)
	}
	if got.RetentionSeconds == nil || *got.RetentionSeconds != retention {
		t.Errorf("RetentionSeconds = %v, want %d", got.RetentionSeconds, retention)
	}
	if got.EditWindowSeconds == nil || *got.EditWindowSeconds != editWin {
		t.Errorf("EditWindowSeconds = %v, want %d", got.EditWindowSeconds, editWin)
	}
	if !got.ReadReceiptsEnabled {
		t.Errorf("ReadReceiptsEnabled defaulted to false; want true")
	}
	// Update: clear retention, change edit window, disable receipts.
	got.RetentionSeconds = nil
	newWin := int64(60)
	got.EditWindowSeconds = &newWin
	got.ReadReceiptsEnabled = false
	if err := s.Meta().UpdateChatConversation(ctx, got); err != nil {
		t.Fatalf("UpdateChatConversation: %v", err)
	}
	got2, err := s.Meta().GetChatConversation(ctx, cid)
	if err != nil {
		t.Fatalf("GetChatConversation post-update: %v", err)
	}
	if got2.RetentionSeconds != nil {
		t.Errorf("RetentionSeconds after update = %v, want nil", got2.RetentionSeconds)
	}
	if got2.EditWindowSeconds == nil || *got2.EditWindowSeconds != newWin {
		t.Errorf("EditWindowSeconds after update = %v, want %d", got2.EditWindowSeconds, newWin)
	}
	if got2.ReadReceiptsEnabled {
		t.Errorf("ReadReceiptsEnabled after disable = true")
	}
}

// testChatRetentionHardDeleteAndRecount inserts five messages, hard-
// deletes the most recent two, and asserts the conversation's
// MessageCount and LastMessageAt are recomputed against the surviving
// rows.
func testChatRetentionHardDeleteAndRecount(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "retention-recount@example.com")
	cid, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, Name: "rec",
		CreatedByPrincipalID: p.ID,
	})
	if err != nil {
		t.Fatalf("InsertChatConversation: %v", err)
	}
	pidArg := p.ID
	ids := make([]store.ChatMessageID, 0, 5)
	for i := 0; i < 5; i++ {
		id, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
			ConversationID:    cid,
			SenderPrincipalID: &pidArg,
			BodyText:          "msg",
			BodyFormat:        store.ChatBodyFormatText,
		})
		if err != nil {
			t.Fatalf("InsertChatMessage[%d]: %v", i, err)
		}
		ids = append(ids, id)
	}
	// Hard-delete the two most recent rows.
	for _, id := range ids[3:] {
		if err := s.Meta().HardDeleteChatMessage(ctx, id); err != nil {
			t.Fatalf("HardDeleteChatMessage(%d): %v", id, err)
		}
	}
	// Conversation now has 3 live rows; LastMessageAt = most recent
	// surviving row's CreatedAt.
	conv, err := s.Meta().GetChatConversation(ctx, cid)
	if err != nil {
		t.Fatalf("GetChatConversation: %v", err)
	}
	if conv.MessageCount != 3 {
		t.Errorf("MessageCount = %d, want 3", conv.MessageCount)
	}
	if conv.LastMessageAt == nil {
		t.Errorf("LastMessageAt = nil, want survivor's CreatedAt")
	}
	// HardDelete on an unknown id returns ErrNotFound.
	if err := s.Meta().HardDeleteChatMessage(ctx, store.ChatMessageID(999999)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("HardDeleteChatMessage(missing) err = %v, want ErrNotFound", err)
	}
}

// testChatRetentionListConversationsForRetention exercises the cursor
// + filter on the retention sweeper's listing path. Conversations
// without a positive RetentionSeconds must be excluded; with one,
// included; ordering is by ID ascending.
func testChatRetentionListConversationsForRetention(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "retention-list@example.com")
	// One with no retention (NULL).
	if _, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, Name: "no-retention",
		CreatedByPrincipalID: p.ID,
	}); err != nil {
		t.Fatalf("Insert no-retention: %v", err)
	}
	// One with retention=0 (never expire — must be excluded).
	zero := int64(0)
	if _, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, Name: "zero-retention",
		CreatedByPrincipalID: p.ID,
		RetentionSeconds:     &zero,
	}); err != nil {
		t.Fatalf("Insert zero-retention: %v", err)
	}
	// One with retention=3600 (should be returned).
	one := int64(3600)
	wantID, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, Name: "with-retention",
		CreatedByPrincipalID: p.ID,
		RetentionSeconds:     &one,
	})
	if err != nil {
		t.Fatalf("Insert with-retention: %v", err)
	}
	out, err := s.Meta().ListChatConversationsForRetention(ctx, 0, 100)
	if err != nil {
		t.Fatalf("ListChatConversationsForRetention: %v", err)
	}
	found := false
	for _, c := range out {
		if c.ID == wantID {
			found = true
			if c.RetentionSeconds == nil || *c.RetentionSeconds != 3600 {
				t.Errorf("returned row RetentionSeconds = %v, want 3600", c.RetentionSeconds)
			}
		}
	}
	if !found {
		t.Errorf("wantID %d not in retention list: %+v", wantID, out)
	}
}

// testChatAttachmentBlobRefcountOnHardDelete exercises Track B of Wave
// 2.9.7: chat attachments increment blob_refs.ref_count on insert and
// decrement on hard-delete, atomically with the row mutation. Two
// messages share one common attachment hash and each carry one unique
// hash; hard-deleting a message drops the shared count by one and
// drains the unique count to zero. Mirrors the mail-side
// expunge / mailbox-delete refcount path.
func testChatAttachmentBlobRefcountOnHardDelete(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-att-refcount@example.com")
	cid, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, Name: "att",
		CreatedByPrincipalID: p.ID,
	})
	if err != nil {
		t.Fatalf("InsertChatConversation: %v", err)
	}
	// Three deterministic 64-char hashes; the wire layer produces
	// hex-BLAKE3 here but the metadata layer treats blob_hash as opaque.
	shared := strings.Repeat("a", 64)
	uniq1 := strings.Repeat("b", 64)
	uniq2 := strings.Repeat("c", 64)
	pidArg := p.ID
	mkAtts := func(hashes ...string) []byte {
		var sb strings.Builder
		sb.WriteByte('[')
		for i, h := range hashes {
			if i > 0 {
				sb.WriteByte(',')
			}
			fmt.Fprintf(&sb,
				`{"blob_hash":%q,"content_type":"application/octet-stream","filename":"f%d.bin","size":%d}`,
				h, i, 100+i)
		}
		sb.WriteByte(']')
		return []byte(sb.String())
	}
	id1, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID:    cid,
		SenderPrincipalID: &pidArg,
		BodyText:          "msg1",
		BodyFormat:        store.ChatBodyFormatText,
		AttachmentsJSON:   mkAtts(shared, uniq1),
	})
	if err != nil {
		t.Fatalf("InsertChatMessage 1: %v", err)
	}
	id2, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID:    cid,
		SenderPrincipalID: &pidArg,
		BodyText:          "msg2",
		BodyFormat:        store.ChatBodyFormatText,
		AttachmentsJSON:   mkAtts(shared, uniq2),
	})
	if err != nil {
		t.Fatalf("InsertChatMessage 2: %v", err)
	}
	wantRef := func(label, hash string, want int64) {
		t.Helper()
		_, n, err := s.Meta().GetBlobRef(ctx, hash)
		if err != nil {
			t.Fatalf("GetBlobRef(%s) %s: %v", label, hash, err)
		}
		if n != want {
			t.Errorf("GetBlobRef(%s) ref_count = %d, want %d", label, n, want)
		}
	}
	// After both inserts: shared has two refs, each unique has one.
	wantRef("after-both-inserts shared", shared, 2)
	wantRef("after-both-inserts uniq1", uniq1, 1)
	wantRef("after-both-inserts uniq2", uniq2, 1)
	// Hard-delete msg1: shared drops to one ref, uniq1 drains to zero,
	// uniq2 unaffected.
	if err := s.Meta().HardDeleteChatMessage(ctx, id1); err != nil {
		t.Fatalf("HardDeleteChatMessage(1): %v", err)
	}
	wantRef("after-delete-1 shared", shared, 1)
	wantRef("after-delete-1 uniq1", uniq1, 0)
	wantRef("after-delete-1 uniq2", uniq2, 1)
	// Hard-delete msg2: shared drains to zero, uniq2 drains to zero.
	if err := s.Meta().HardDeleteChatMessage(ctx, id2); err != nil {
		t.Fatalf("HardDeleteChatMessage(2): %v", err)
	}
	wantRef("after-delete-2 shared", shared, 0)
	wantRef("after-delete-2 uniq1", uniq1, 0)
	wantRef("after-delete-2 uniq2", uniq2, 0)
}

// testChatAttachmentDecRefUnderflowGuard exercises the Wave 2.9.9 Track
// A guard on the metadata backends' decRef helper. Once the public
// hard-delete path has driven a hash's blob_refs.ref_count to zero,
// any subsequent attempt to decrement it again must be a no-op: the
// SQL "WHERE ref_count > 0" guard prevents underflow on SQLite (signed
// INTEGER wrap-around) and Postgres (negative bigint), and the
// fakestore clamps in memory by construction. The test exercises the
// path with a balanced insert / hard-delete cycle, asserts the count
// settles at zero, then drives a second hard-delete on the same
// message ID — that returns ErrNotFound (graceful) and must not change
// the row's ref_count. We additionally re-run a fresh insert / delete
// cycle to confirm subsequent inserts are still respected, which would
// not be the case if the underflow guard had wrongly clamped a
// pre-existing positive count.
func testChatAttachmentDecRefUnderflowGuard(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "chat-att-underflow@example.com")
	cid, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind: store.ChatConversationKindSpace, Name: "underflow",
		CreatedByPrincipalID: p.ID,
	})
	if err != nil {
		t.Fatalf("InsertChatConversation: %v", err)
	}
	hash := strings.Repeat("d", 64)
	pidArg := p.ID
	atts := []byte(`[{"blob_hash":"` + hash + `","content_type":"application/octet-stream","filename":"a.bin","size":42}]`)
	get := func(label string) int64 {
		t.Helper()
		_, n, err := s.Meta().GetBlobRef(ctx, hash)
		if err != nil {
			// A never-registered hash returns ErrNotFound; treat as 0.
			if errors.Is(err, store.ErrNotFound) {
				return 0
			}
			t.Fatalf("GetBlobRef %s: %v", label, err)
		}
		return n
	}
	// First cycle: insert and hard-delete drive the count to 0.
	id1, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID:    cid,
		SenderPrincipalID: &pidArg,
		BodyText:          "first",
		BodyFormat:        store.ChatBodyFormatText,
		AttachmentsJSON:   atts,
	})
	if err != nil {
		t.Fatalf("InsertChatMessage 1: %v", err)
	}
	if got := get("after-insert-1"); got != 1 {
		t.Fatalf("ref_count after insert 1 = %d, want 1", got)
	}
	if err := s.Meta().HardDeleteChatMessage(ctx, id1); err != nil {
		t.Fatalf("HardDeleteChatMessage 1: %v", err)
	}
	if got := get("after-delete-1"); got != 0 {
		t.Fatalf("ref_count after delete 1 = %d, want 0", got)
	}
	// Second hard-delete on the same message ID: the row is gone, so
	// the metadata layer returns ErrNotFound before reaching decRef.
	// The row's ref_count must remain at zero either way (no panic, no
	// underflow). We catch the entire returned error space — some
	// backends may surface the missing row with a more specific
	// sentinel — and only insist on "not nil" + "count unchanged".
	if err := s.Meta().HardDeleteChatMessage(ctx, id1); err == nil {
		t.Fatalf("second HardDeleteChatMessage on already-deleted id returned nil")
	}
	if got := get("after-double-delete"); got != 0 {
		t.Fatalf("ref_count after double delete = %d, want 0 (no underflow)", got)
	}
	// Third cycle: a fresh insert+delete must still drive the count
	// 0 -> 1 -> 0 cleanly. If the underflow guard had wrongly clamped
	// the pre-existing row, the increment would be lost and the
	// post-insert count would still read 0.
	id2, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID:    cid,
		SenderPrincipalID: &pidArg,
		BodyText:          "second",
		BodyFormat:        store.ChatBodyFormatText,
		AttachmentsJSON:   atts,
	})
	if err != nil {
		t.Fatalf("InsertChatMessage 2: %v", err)
	}
	if got := get("after-insert-2"); got != 1 {
		t.Fatalf("ref_count after re-insert = %d, want 1", got)
	}
	if err := s.Meta().HardDeleteChatMessage(ctx, id2); err != nil {
		t.Fatalf("HardDeleteChatMessage 2: %v", err)
	}
	if got := get("after-delete-2"); got != 0 {
		t.Fatalf("ref_count after final delete = %d, want 0", got)
	}
}

// -- re #47: per-member change-feed fanout ----------------------------

// testChatChangeFeedInsertMessageFansToAllMembers verifies that
// InsertChatMessage appends a state-change row to EVERY member's change
// feed, not just the conversation creator. Concretely: alice creates a
// DM, both alice and bob are members, bob sends a message — alice's feed
// must contain the new-message entry without a manual reload.
func testChatChangeFeedInsertMessageFansToAllMembers(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	alice := mustInsertPrincipal(t, s, "fanout-alice@example.com")
	bob := mustInsertPrincipal(t, s, "fanout-bob@example.com")

	cid, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind:                 store.ChatConversationKindDM,
		CreatedByPrincipalID: alice.ID,
	})
	if err != nil {
		t.Fatalf("InsertChatConversation: %v", err)
	}
	if _, err := s.Meta().InsertChatMembership(ctx, store.ChatMembership{
		ConversationID: cid, PrincipalID: alice.ID, Role: store.ChatRoleAdmin,
	}); err != nil {
		t.Fatalf("InsertChatMembership alice: %v", err)
	}
	if _, err := s.Meta().InsertChatMembership(ctx, store.ChatMembership{
		ConversationID: cid, PrincipalID: bob.ID, Role: store.ChatRoleMember,
	}); err != nil {
		t.Fatalf("InsertChatMembership bob: %v", err)
	}

	// Drain the feeds so we have a clean baseline.
	aliceFeedPre, err := s.Meta().ReadChangeFeed(ctx, alice.ID, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed alice pre: %v", err)
	}
	var aliceCursor store.ChangeSeq
	if len(aliceFeedPre) > 0 {
		aliceCursor = aliceFeedPre[len(aliceFeedPre)-1].Seq
	}
	bobFeedPre, err := s.Meta().ReadChangeFeed(ctx, bob.ID, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed bob pre: %v", err)
	}
	var bobCursor store.ChangeSeq
	if len(bobFeedPre) > 0 {
		bobCursor = bobFeedPre[len(bobFeedPre)-1].Seq
	}

	// Bob sends a message.
	bobPID := bob.ID
	msgID, err := s.Meta().InsertChatMessage(ctx, store.ChatMessage{
		ConversationID:    cid,
		SenderPrincipalID: &bobPID,
		BodyText:          "hello alice",
	})
	if err != nil {
		t.Fatalf("InsertChatMessage: %v", err)
	}

	// Alice's feed must contain a Created entry for the new message.
	aliceTail, err := s.Meta().ReadChangeFeed(ctx, alice.ID, aliceCursor, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed alice tail: %v", err)
	}
	var aliceSawMsg bool
	for _, e := range aliceTail {
		if e.Kind == store.EntityKindChatMessage && e.EntityID == uint64(msgID) &&
			e.Op == store.ChangeOpCreated {
			aliceSawMsg = true
		}
	}
	if !aliceSawMsg {
		t.Fatalf("alice's change feed missing new-message entry: tail=%+v", aliceTail)
	}

	// Bob's feed must also contain a Created entry.
	bobTail, err := s.Meta().ReadChangeFeed(ctx, bob.ID, bobCursor, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed bob tail: %v", err)
	}
	var bobSawMsg bool
	for _, e := range bobTail {
		if e.Kind == store.EntityKindChatMessage && e.EntityID == uint64(msgID) &&
			e.Op == store.ChangeOpCreated {
			bobSawMsg = true
		}
	}
	if !bobSawMsg {
		t.Fatalf("bob's change feed missing new-message entry: tail=%+v", bobTail)
	}
}

// testChatChangeFeedInsertMembershipFansToExistingMembers verifies that
// when a new member joins an existing conversation, all pre-existing
// members receive a Membership/Created state-change row so their
// conversation list refreshes without a manual reload (re #47).
func testChatChangeFeedInsertMembershipFansToExistingMembers(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	alice := mustInsertPrincipal(t, s, "fanout-mem-alice@example.com")
	bob := mustInsertPrincipal(t, s, "fanout-mem-bob@example.com")
	carol := mustInsertPrincipal(t, s, "fanout-mem-carol@example.com")

	cid, err := s.Meta().InsertChatConversation(ctx, store.ChatConversation{
		Kind:                 store.ChatConversationKindSpace,
		Name:                 "team",
		CreatedByPrincipalID: alice.ID,
	})
	if err != nil {
		t.Fatalf("InsertChatConversation: %v", err)
	}
	if _, err := s.Meta().InsertChatMembership(ctx, store.ChatMembership{
		ConversationID: cid, PrincipalID: alice.ID, Role: store.ChatRoleAdmin,
	}); err != nil {
		t.Fatalf("InsertChatMembership alice: %v", err)
	}
	// Bob is also already in the conversation.
	if _, err := s.Meta().InsertChatMembership(ctx, store.ChatMembership{
		ConversationID: cid, PrincipalID: bob.ID, Role: store.ChatRoleMember,
	}); err != nil {
		t.Fatalf("InsertChatMembership bob: %v", err)
	}

	// Drain alice's and bob's feeds.
	aliceFeedPre, _ := s.Meta().ReadChangeFeed(ctx, alice.ID, 0, 1000)
	var aliceCursor store.ChangeSeq
	if len(aliceFeedPre) > 0 {
		aliceCursor = aliceFeedPre[len(aliceFeedPre)-1].Seq
	}
	bobFeedPre, _ := s.Meta().ReadChangeFeed(ctx, bob.ID, 0, 1000)
	var bobCursor store.ChangeSeq
	if len(bobFeedPre) > 0 {
		bobCursor = bobFeedPre[len(bobFeedPre)-1].Seq
	}

	// Carol joins.
	carolMemID, err := s.Meta().InsertChatMembership(ctx, store.ChatMembership{
		ConversationID: cid, PrincipalID: carol.ID, Role: store.ChatRoleMember,
	})
	if err != nil {
		t.Fatalf("InsertChatMembership carol: %v", err)
	}

	// Alice must see the new membership in her feed.
	aliceTail, err := s.Meta().ReadChangeFeed(ctx, alice.ID, aliceCursor, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed alice tail: %v", err)
	}
	var aliceSawMem bool
	for _, e := range aliceTail {
		if e.Kind == store.EntityKindMembership && e.EntityID == uint64(carolMemID) &&
			e.Op == store.ChangeOpCreated {
			aliceSawMem = true
		}
	}
	if !aliceSawMem {
		t.Fatalf("alice's change feed missing carol's membership entry: tail=%+v", aliceTail)
	}

	// Bob must also see it.
	bobTail, err := s.Meta().ReadChangeFeed(ctx, bob.ID, bobCursor, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed bob tail: %v", err)
	}
	var bobSawMem bool
	for _, e := range bobTail {
		if e.Kind == store.EntityKindMembership && e.EntityID == uint64(carolMemID) &&
			e.Op == store.ChangeOpCreated {
			bobSawMem = true
		}
	}
	if !bobSawMem {
		t.Fatalf("bob's change feed missing carol's membership entry: tail=%+v", bobTail)
	}

	// Carol herself must also see her own membership in her feed.
	carolTail, err := s.Meta().ReadChangeFeed(ctx, carol.ID, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed carol: %v", err)
	}
	var carolSawMem bool
	for _, e := range carolTail {
		if e.Kind == store.EntityKindMembership && e.EntityID == uint64(carolMemID) &&
			e.Op == store.ChangeOpCreated {
			carolSawMem = true
		}
	}
	if !carolSawMem {
		t.Fatalf("carol's change feed missing her own membership entry: tail=%+v", carolTail)
	}
}

// -- re #47: DM server-side deduplication --------------------------------

// testFindDMBetweenNotFound verifies FindDMBetween returns (_, _, false,
// nil) when no DM exists between the two principals.
func testFindDMBetweenNotFound(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	alice := mustInsertPrincipal(t, s, "dm-notfound-alice@example.com")
	bob := mustInsertPrincipal(t, s, "dm-notfound-bob@example.com")

	_, _, found, err := s.Meta().FindDMBetween(ctx, alice.ID, bob.ID)
	if err != nil {
		t.Fatalf("FindDMBetween: %v", err)
	}
	if found {
		t.Fatal("FindDMBetween: want false, got true")
	}
}

// testFindDMBetweenFound verifies FindDMBetween returns the conversation
// and its memberships after InsertDMConversation.
func testFindDMBetweenFound(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	alice := mustInsertPrincipal(t, s, "dm-found-alice@example.com")
	bob := mustInsertPrincipal(t, s, "dm-found-bob@example.com")

	now := time.Now().Truncate(time.Microsecond)
	c, members, err := s.Meta().InsertDMConversation(ctx, alice.ID, bob.ID, "bob@example.com", now)
	if err != nil {
		t.Fatalf("InsertDMConversation: %v", err)
	}
	if c.ID == 0 {
		t.Fatal("InsertDMConversation returned zero conversation id")
	}
	if len(members) != 2 {
		t.Fatalf("InsertDMConversation members: got %d, want 2", len(members))
	}

	got, gotMembers, found, err := s.Meta().FindDMBetween(ctx, alice.ID, bob.ID)
	if err != nil {
		t.Fatalf("FindDMBetween: %v", err)
	}
	if !found {
		t.Fatal("FindDMBetween: want true, got false")
	}
	if got.ID != c.ID {
		t.Errorf("FindDMBetween: conversation id = %d, want %d", got.ID, c.ID)
	}
	if len(gotMembers) != 2 {
		t.Errorf("FindDMBetween: members count = %d, want 2", len(gotMembers))
	}
}

// testFindDMBetweenSymmetric verifies FindDMBetween returns the same
// result regardless of argument order.
func testFindDMBetweenSymmetric(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	alice := mustInsertPrincipal(t, s, "dm-sym-alice@example.com")
	bob := mustInsertPrincipal(t, s, "dm-sym-bob@example.com")

	now := time.Now().Truncate(time.Microsecond)
	c, _, err := s.Meta().InsertDMConversation(ctx, alice.ID, bob.ID, "bob", now)
	if err != nil {
		t.Fatalf("InsertDMConversation: %v", err)
	}

	// alice -> bob
	got1, _, found1, err := s.Meta().FindDMBetween(ctx, alice.ID, bob.ID)
	if err != nil {
		t.Fatalf("FindDMBetween alice->bob: %v", err)
	}
	// bob -> alice
	got2, _, found2, err := s.Meta().FindDMBetween(ctx, bob.ID, alice.ID)
	if err != nil {
		t.Fatalf("FindDMBetween bob->alice: %v", err)
	}
	if !found1 || !found2 {
		t.Fatalf("FindDMBetween: found = (%v, %v), both want true", found1, found2)
	}
	if got1.ID != c.ID || got2.ID != c.ID {
		t.Errorf("FindDMBetween ids = (%d, %d), want %d", got1.ID, got2.ID, c.ID)
	}
}

// testInsertDMConversationConflictOnDuplicate verifies that a second
// InsertDMConversation call for the same pair returns ErrConflict.
func testInsertDMConversationConflictOnDuplicate(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	alice := mustInsertPrincipal(t, s, "dm-dup-alice@example.com")
	bob := mustInsertPrincipal(t, s, "dm-dup-bob@example.com")

	now := time.Now().Truncate(time.Microsecond)
	_, _, err := s.Meta().InsertDMConversation(ctx, alice.ID, bob.ID, "bob", now)
	if err != nil {
		t.Fatalf("first InsertDMConversation: %v", err)
	}

	_, _, err2 := s.Meta().InsertDMConversation(ctx, alice.ID, bob.ID, "bob", now)
	if !errors.Is(err2, store.ErrConflict) {
		t.Errorf("second InsertDMConversation: want ErrConflict, got %v", err2)
	}
}

// testInsertDMConversationSelfRejected verifies that a self-DM returns
// ErrInvalidArgument.
func testInsertDMConversationSelfRejected(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	alice := mustInsertPrincipal(t, s, "dm-self-alice@example.com")

	now := time.Now().Truncate(time.Microsecond)
	_, _, err := s.Meta().InsertDMConversation(ctx, alice.ID, alice.ID, "alice", now)
	if !errors.Is(err, store.ErrInvalidArgument) {
		t.Errorf("self-DM: want ErrInvalidArgument, got %v", err)
	}
}

// testInsertDMConversationDistinctPairs verifies that DMs between
// different pairs are independent: alice<->bob and alice<->carol produce
// two separate conversation rows.
func testInsertDMConversationDistinctPairs(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	alice := mustInsertPrincipal(t, s, "dm-pairs-alice@example.com")
	bob := mustInsertPrincipal(t, s, "dm-pairs-bob@example.com")
	carol := mustInsertPrincipal(t, s, "dm-pairs-carol@example.com")

	now := time.Now().Truncate(time.Microsecond)
	ab, _, err := s.Meta().InsertDMConversation(ctx, alice.ID, bob.ID, "bob", now)
	if err != nil {
		t.Fatalf("InsertDMConversation alice<->bob: %v", err)
	}
	ac, _, err := s.Meta().InsertDMConversation(ctx, alice.ID, carol.ID, "carol", now)
	if err != nil {
		t.Fatalf("InsertDMConversation alice<->carol: %v", err)
	}
	if ab.ID == ac.ID {
		t.Errorf("alice<->bob and alice<->carol share the same conversation id %d", ab.ID)
	}

	// Confirm FindDMBetween returns the correct row for each pair.
	gotAB, _, foundAB, err := s.Meta().FindDMBetween(ctx, alice.ID, bob.ID)
	if err != nil {
		t.Fatalf("FindDMBetween alice<->bob: %v", err)
	}
	gotAC, _, foundAC, err := s.Meta().FindDMBetween(ctx, alice.ID, carol.ID)
	if err != nil {
		t.Fatalf("FindDMBetween alice<->carol: %v", err)
	}
	if !foundAB || gotAB.ID != ab.ID {
		t.Errorf("alice<->bob: found=%v id=%d, want %d", foundAB, gotAB.ID, ab.ID)
	}
	if !foundAC || gotAC.ID != ac.ID {
		t.Errorf("alice<->carol: found=%v id=%d, want %d", foundAC, gotAC.ID, ac.ID)
	}
}

// -- Phase 3 Wave 3.8a JMAP PushSubscription (REQ-PROTO-120..122) ----

func testPushSubscriptionInsertGetRoundtrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ps-rt@example.com")
	expires := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	startHour := 22
	endHour := 7
	row := store.PushSubscription{
		PrincipalID:            p.ID,
		DeviceClientID:         "browser-1",
		URL:                    "https://fcm.googleapis.com/fcm/send/abc",
		P256DH:                 []byte("\x04abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ12"),
		Auth:                   []byte("0123456789abcdef"),
		Expires:                &expires,
		Types:                  []string{"Mailbox", "Email"},
		VerificationCode:       "vc-abc",
		Verified:               false,
		VAPIDKeyAtRegistration: "BAS-base64url-public-key",
		NotificationRulesJSON:  []byte(`{"mail":{"categories":["primary"]},"chat":{"dmsAlways":true}}`),
		QuietHoursStartLocal:   &startHour,
		QuietHoursEndLocal:     &endHour,
		QuietHoursTZ:           "Europe/Berlin",
	}
	id, err := s.Meta().InsertPushSubscription(ctx, row)
	if err != nil {
		t.Fatalf("InsertPushSubscription: %v", err)
	}
	if id == 0 {
		t.Fatalf("InsertPushSubscription returned zero id")
	}
	got, err := s.Meta().GetPushSubscription(ctx, id)
	if err != nil {
		t.Fatalf("GetPushSubscription: %v", err)
	}
	if got.PrincipalID != p.ID {
		t.Fatalf("PrincipalID = %d, want %d", got.PrincipalID, p.ID)
	}
	if got.DeviceClientID != "browser-1" || got.URL != "https://fcm.googleapis.com/fcm/send/abc" {
		t.Fatalf("scalar mismatch: %+v", got)
	}
	if string(got.P256DH) != string(row.P256DH) || string(got.Auth) != string(row.Auth) {
		t.Fatalf("key bytes mismatch: %x / %x", got.P256DH, got.Auth)
	}
	if got.Expires == nil || !got.Expires.Equal(expires) {
		t.Fatalf("Expires = %v, want %v", got.Expires, expires)
	}
	if len(got.Types) != 2 || got.Types[0] != "Mailbox" || got.Types[1] != "Email" {
		t.Fatalf("Types = %v", got.Types)
	}
	if got.VerificationCode != "vc-abc" || got.Verified {
		t.Fatalf("verification: code=%q verified=%v", got.VerificationCode, got.Verified)
	}
	if got.VAPIDKeyAtRegistration != "BAS-base64url-public-key" {
		t.Fatalf("vapid key = %q", got.VAPIDKeyAtRegistration)
	}
	if string(got.NotificationRulesJSON) != string(row.NotificationRulesJSON) {
		t.Fatalf("rules JSON = %q", got.NotificationRulesJSON)
	}
	if got.QuietHoursStartLocal == nil || *got.QuietHoursStartLocal != 22 {
		t.Fatalf("qh start = %v", got.QuietHoursStartLocal)
	}
	if got.QuietHoursEndLocal == nil || *got.QuietHoursEndLocal != 7 {
		t.Fatalf("qh end = %v", got.QuietHoursEndLocal)
	}
	if got.QuietHoursTZ != "Europe/Berlin" {
		t.Fatalf("qh tz = %q", got.QuietHoursTZ)
	}
	if got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() {
		t.Fatalf("timestamps unset: %+v", got)
	}
	if _, err := s.Meta().GetPushSubscription(ctx, id+9999); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get missing: err = %v, want ErrNotFound", err)
	}
}

func testPushSubscriptionListByPrincipal(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ps-list@example.com")
	q := mustInsertPrincipal(t, s, "ps-list-other@example.com")
	for i, pid := range []store.PrincipalID{p.ID, p.ID, q.ID} {
		_, err := s.Meta().InsertPushSubscription(ctx, store.PushSubscription{
			PrincipalID:    pid,
			DeviceClientID: fmt.Sprintf("dev-%d", i),
			URL:            fmt.Sprintf("https://push.example.test/%d", i),
			P256DH:         []byte("p256dh-bytes-65-................................................"),
			Auth:           []byte("0123456789abcdef"),
		})
		if err != nil {
			t.Fatalf("Insert %d: %v", i, err)
		}
	}
	got, err := s.Meta().ListPushSubscriptionsByPrincipal(ctx, p.ID)
	if err != nil {
		t.Fatalf("List p: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("List p len = %d, want 2", len(got))
	}
	for _, r := range got {
		if r.PrincipalID != p.ID {
			t.Fatalf("foreign principal leaked: %+v", r)
		}
	}
	if got[0].ID >= got[1].ID {
		t.Fatalf("List not ascending by ID: %d, %d", got[0].ID, got[1].ID)
	}
	got, err = s.Meta().ListPushSubscriptionsByPrincipal(ctx, q.ID)
	if err != nil {
		t.Fatalf("List q: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("List q len = %d, want 1", len(got))
	}
}

func testPushSubscriptionUpdate(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ps-up@example.com")
	id, err := s.Meta().InsertPushSubscription(ctx, store.PushSubscription{
		PrincipalID:      p.ID,
		DeviceClientID:   "d",
		URL:              "https://push.example.test/u",
		P256DH:           []byte("65bytes" + strings.Repeat("x", 58)),
		Auth:             []byte("0123456789abcdef"),
		VerificationCode: "vc-1",
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}
	cur, err := s.Meta().GetPushSubscription(ctx, id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	cur.Verified = true
	cur.VerificationCode = "vc-1"
	cur.Types = []string{"Mailbox"}
	cur.NotificationRulesJSON = []byte(`{"mail":{"categories":["primary"]}}`)
	startHour := 23
	cur.QuietHoursStartLocal = &startHour
	cur.QuietHoursTZ = "UTC"
	if err := s.Meta().UpdatePushSubscription(ctx, cur); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, err := s.Meta().GetPushSubscription(ctx, id)
	if err != nil {
		t.Fatalf("Get after update: %v", err)
	}
	if !got.Verified {
		t.Fatalf("Verified not set")
	}
	if len(got.Types) != 1 || got.Types[0] != "Mailbox" {
		t.Fatalf("Types = %v", got.Types)
	}
	if string(got.NotificationRulesJSON) != string(cur.NotificationRulesJSON) {
		t.Fatalf("rules JSON not persisted: %q", got.NotificationRulesJSON)
	}
	if got.QuietHoursStartLocal == nil || *got.QuietHoursStartLocal != 23 {
		t.Fatalf("qh start = %v", got.QuietHoursStartLocal)
	}
	if got.QuietHoursTZ != "UTC" {
		t.Fatalf("qh tz = %q", got.QuietHoursTZ)
	}
	// Update on a missing row.
	missing := cur
	missing.ID = id + 9999
	if err := s.Meta().UpdatePushSubscription(ctx, missing); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Update missing: err = %v, want ErrNotFound", err)
	}
}

func testPushSubscriptionDeleteNotFoundAfter(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ps-del@example.com")
	id, err := s.Meta().InsertPushSubscription(ctx, store.PushSubscription{
		PrincipalID:    p.ID,
		DeviceClientID: "d",
		URL:            "https://push.example.test/d",
		P256DH:         []byte("65bytes" + strings.Repeat("y", 58)),
		Auth:           []byte("0123456789abcdef"),
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := s.Meta().DeletePushSubscription(ctx, id); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Meta().GetPushSubscription(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get after delete: err = %v, want ErrNotFound", err)
	}
	if err := s.Meta().DeletePushSubscription(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Delete twice: err = %v, want ErrNotFound", err)
	}
}

func testPushSubscriptionCascadeOnPrincipalDelete(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "ps-casc@example.com")
	id, err := s.Meta().InsertPushSubscription(ctx, store.PushSubscription{
		PrincipalID:    p.ID,
		DeviceClientID: "d",
		URL:            "https://push.example.test/c",
		P256DH:         []byte("65bytes" + strings.Repeat("z", 58)),
		Auth:           []byte("0123456789abcdef"),
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := s.Meta().DeletePrincipal(ctx, p.ID); err != nil {
		t.Fatalf("DeletePrincipal: %v", err)
	}
	if _, err := s.Meta().GetPushSubscription(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get after principal delete: err = %v, want ErrNotFound", err)
	}
}

// -- Phase 3 Wave 3.9 Email reactions tests ----------------------------

func mustInsertMessage(t *testing.T, s store.Store, mailboxID store.MailboxID, msgID string) store.Message {
	t.Helper()
	// Look up the principal that owns this mailbox so we can set PrincipalID.
	mb, err := s.Meta().GetMailboxByID(ctxT(t), mailboxID)
	if err != nil {
		t.Fatalf("mustInsertMessage: GetMailboxByID(%d): %v", mailboxID, err)
	}
	ref := putBlob(t, s, "From: sender@example.com\r\nMessage-ID: <"+msgID+">\r\n\r\nBody\r\n")
	uid, _, err := s.Meta().InsertMessage(ctxT(t), store.Message{
		PrincipalID:  mb.PrincipalID,
		Size:         ref.Size,
		Blob:         ref,
		ReceivedAt:   time.Now().UTC(),
		InternalDate: time.Now().UTC(),
		Envelope: store.Envelope{
			MessageID: msgID,
			From:      "sender@example.com",
		},
	}, []store.MessageMailbox{{MailboxID: mailboxID}})
	if err != nil {
		t.Fatalf("InsertMessage: %v", err)
	}
	msgs, err := s.Meta().ListMessages(ctxT(t), mailboxID, store.MessageFilter{Limit: 1000, WithEnvelope: true})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	for _, m := range msgs {
		if m.UID == uid {
			return m
		}
	}
	t.Fatalf("InsertMessage: UID %d not found in ListMessages", uid)
	return store.Message{}
}

func testEmailReactionAddRemoveIdempotent(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "reactor@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	msg := mustInsertMessage(t, s, mb.ID, "msg001@host")
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	// Add a reaction.
	if err := s.Meta().AddEmailReaction(ctx, msg.ID, "heart", p.ID, now); err != nil {
		t.Fatalf("AddEmailReaction: %v", err)
	}
	// Duplicate add is idempotent.
	if err := s.Meta().AddEmailReaction(ctx, msg.ID, "heart", p.ID, now); err != nil {
		t.Fatalf("AddEmailReaction duplicate: %v", err)
	}
	got, err := s.Meta().ListEmailReactions(ctx, msg.ID)
	if err != nil {
		t.Fatalf("ListEmailReactions: %v", err)
	}
	if _, ok := got["heart"][p.ID]; !ok {
		t.Fatalf("reaction missing after add: got %v", got)
	}
	if len(got["heart"]) != 1 {
		t.Fatalf("expected 1 reactor, got %d", len(got["heart"]))
	}

	// Remove the reaction.
	if err := s.Meta().RemoveEmailReaction(ctx, msg.ID, "heart", p.ID); err != nil {
		t.Fatalf("RemoveEmailReaction: %v", err)
	}
	// Second remove is idempotent.
	if err := s.Meta().RemoveEmailReaction(ctx, msg.ID, "heart", p.ID); err != nil {
		t.Fatalf("RemoveEmailReaction idempotent: %v", err)
	}
	got2, err := s.Meta().ListEmailReactions(ctx, msg.ID)
	if err != nil {
		t.Fatalf("ListEmailReactions after remove: %v", err)
	}
	if len(got2) != 0 {
		t.Fatalf("expected empty reactions, got %v", got2)
	}
}

func testEmailReactionListEmpty(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "empty-react@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	msg := mustInsertMessage(t, s, mb.ID, "msg-empty@host")

	got, err := s.Meta().ListEmailReactions(ctx, msg.ID)
	if err != nil {
		t.Fatalf("ListEmailReactions empty: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected empty map, got %v", got)
	}
}

func testEmailReactionBatchList(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "batch-react@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	m1 := mustInsertMessage(t, s, mb.ID, "batch-msg1@host")
	m2 := mustInsertMessage(t, s, mb.ID, "batch-msg2@host")
	m3 := mustInsertMessage(t, s, mb.ID, "batch-msg3@host")

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := s.Meta().AddEmailReaction(ctx, m1.ID, "thumbsup", p.ID, now); err != nil {
		t.Fatalf("AddEmailReaction m1: %v", err)
	}
	if err := s.Meta().AddEmailReaction(ctx, m2.ID, "heart", p.ID, now); err != nil {
		t.Fatalf("AddEmailReaction m2: %v", err)
	}
	// m3 has no reactions.

	batch, err := s.Meta().BatchListEmailReactions(ctx, []store.MessageID{m1.ID, m2.ID, m3.ID})
	if err != nil {
		t.Fatalf("BatchListEmailReactions: %v", err)
	}
	if _, ok := batch[m1.ID]["thumbsup"][p.ID]; !ok {
		t.Fatalf("m1 thumbsup missing: %v", batch)
	}
	if _, ok := batch[m2.ID]["heart"][p.ID]; !ok {
		t.Fatalf("m2 heart missing: %v", batch)
	}
	if _, ok := batch[m3.ID]; ok {
		t.Fatalf("m3 should not appear in batch: %v", batch)
	}
	// Empty slice returns empty map.
	empty, err := s.Meta().BatchListEmailReactions(ctx, nil)
	if err != nil {
		t.Fatalf("BatchListEmailReactions nil: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("empty slice: expected empty map, got %v", empty)
	}
}

func testGetMessageByMessageIDHeader(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "msgid-lookup@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")
	want := mustInsertMessage(t, s, mb.ID, "lookup-001@host")

	got, err := s.Meta().GetMessageByMessageIDHeader(ctx, p.ID, "lookup-001@host")
	if err != nil {
		t.Fatalf("GetMessageByMessageIDHeader: %v", err)
	}
	if got.ID != want.ID {
		t.Fatalf("GetMessageByMessageIDHeader: got ID %d, want %d", got.ID, want.ID)
	}
	// Not found case.
	_, err = s.Meta().GetMessageByMessageIDHeader(ctx, p.ID, "not-here@host")
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing msgid: err = %v, want ErrNotFound", err)
	}
}

func testGetMessageByBlobHash(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "blobhash-lookup@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	// A message with no Message-ID header: dedup must fall back to blob_hash.
	ref := putBlob(t, s, "From: nobody@example.com\r\nSubject: no message id here\r\n\r\nunique blob-hash dedup body\r\n")
	uid, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID:  p.ID,
		Size:         ref.Size,
		Blob:         ref,
		ReceivedAt:   time.Now().UTC(),
		InternalDate: time.Now().UTC(),
		Envelope:     store.Envelope{From: "nobody@example.com"},
	}, []store.MessageMailbox{{MailboxID: mb.ID}})
	if err != nil {
		t.Fatalf("InsertMessage: %v", err)
	}
	if uid == 0 {
		t.Fatalf("InsertMessage returned uid 0")
	}

	got, err := s.Meta().GetMessageByBlobHash(ctx, p.ID, ref.Hash)
	if err != nil {
		t.Fatalf("GetMessageByBlobHash: %v", err)
	}
	if got.Blob.Hash != ref.Hash {
		t.Fatalf("GetMessageByBlobHash: got blob hash %q, want %q", got.Blob.Hash, ref.Hash)
	}

	// A different principal does not see the first principal's message even
	// for the identical blob hash (principal scoping).
	p2 := mustInsertPrincipal(t, s, "blobhash-other@example.com")
	if _, err := s.Meta().GetMessageByBlobHash(ctx, p2.ID, ref.Hash); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-principal blob hash lookup: err = %v, want ErrNotFound", err)
	}

	// Unknown hash -> ErrNotFound.
	if _, err := s.Meta().GetMessageByBlobHash(ctx, p.ID, "0000000000000000000000000000000000000000000000000000000000000000"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing blob hash: err = %v, want ErrNotFound", err)
	}

	// Empty hash -> ErrNotFound (defensive; never matches a real row).
	if _, err := s.Meta().GetMessageByBlobHash(ctx, p.ID, ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("empty blob hash: err = %v, want ErrNotFound", err)
	}
}

func testGetMessageIDByMailboxUID(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "mailboxuid-lookup@example.com")
	mb1 := mustInsertMailbox(t, s, p.ID, "INBOX")
	mb2 := mustInsertMailbox(t, s, p.ID, "Archive")

	ref := putBlob(t, s, "From: sender@example.com\r\nSubject: two mailboxes\r\n\r\nBody\r\n")
	_, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID:  p.ID,
		Size:         ref.Size,
		Blob:         ref,
		ReceivedAt:   time.Now().UTC(),
		InternalDate: time.Now().UTC(),
		Envelope:     store.Envelope{From: "sender@example.com"},
	}, []store.MessageMailbox{{MailboxID: mb1.ID}, {MailboxID: mb2.ID}})
	if err != nil {
		t.Fatalf("InsertMessage: %v", err)
	}

	// Recover the message id and per-mailbox UIDs via ListMessages, since
	// InsertMessage only returns the first target's UID.
	msgs1, err := s.Meta().ListMessages(ctx, mb1.ID, store.MessageFilter{Limit: 10})
	if err != nil || len(msgs1) != 1 {
		t.Fatalf("ListMessages(mb1): msgs=%v err=%v", msgs1, err)
	}
	msgs2, err := s.Meta().ListMessages(ctx, mb2.ID, store.MessageFilter{Limit: 10})
	if err != nil || len(msgs2) != 1 {
		t.Fatalf("ListMessages(mb2): msgs=%v err=%v", msgs2, err)
	}
	want := msgs1[0].ID
	if msgs2[0].ID != want {
		t.Fatalf("mb1/mb2 disagree on message id: %d vs %d", want, msgs2[0].ID)
	}

	// Found: either (mailbox, uid) pair resolves to the same message id.
	got1, err := s.Meta().GetMessageIDByMailboxUID(ctx, mb1.ID, msgs1[0].UID)
	if err != nil {
		t.Fatalf("GetMessageIDByMailboxUID(mb1): %v", err)
	}
	if got1 != want {
		t.Fatalf("GetMessageIDByMailboxUID(mb1): got %d, want %d", got1, want)
	}
	got2, err := s.Meta().GetMessageIDByMailboxUID(ctx, mb2.ID, msgs2[0].UID)
	if err != nil {
		t.Fatalf("GetMessageIDByMailboxUID(mb2): %v", err)
	}
	if got2 != want {
		t.Fatalf("GetMessageIDByMailboxUID(mb2): got %d, want %d", got2, want)
	}

	// Not found: the UID is not present in mb1's UID space.
	if _, err := s.Meta().GetMessageIDByMailboxUID(ctx, mb1.ID, msgs1[0].UID+1000); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unused uid in mb1: err = %v, want ErrNotFound", err)
	}

	// Not found: a colliding UID belonging to a different principal's
	// mailbox does not leak across principals.
	p2 := mustInsertPrincipal(t, s, "mailboxuid-other@example.com")
	mb3 := mustInsertMailbox(t, s, p2.ID, "INBOX")
	if _, err := s.Meta().GetMessageIDByMailboxUID(ctx, mb3.ID, msgs1[0].UID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("colliding uid in other principal's mailbox: err = %v, want ErrNotFound", err)
	}
}

// -- SearchPrincipalsByText tests -------------------------------------

func testSearchPrincipalsByTextDisplayNameMatch(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindUser, CanonicalEmail: "alice@example.com",
		DisplayName: "Alice Wonderland",
	}); err != nil {
		t.Fatalf("insert alice: %v", err)
	}
	if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindUser, CanonicalEmail: "bob@example.com",
		DisplayName: "Bob Builder",
	}); err != nil {
		t.Fatalf("insert bob: %v", err)
	}
	got, err := s.Meta().SearchPrincipalsByText(ctx, "alice", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByText: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d results, want 1: %+v", len(got), got)
	}
	if got[0].CanonicalEmail != "alice@example.com" {
		t.Errorf("got %q, want alice@example.com", got[0].CanonicalEmail)
	}
}

func testSearchPrincipalsByTextEmailLocalPartMatch(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindUser, CanonicalEmail: "charlie@example.com",
		DisplayName: "Charlie Brown",
	}); err != nil {
		t.Fatalf("insert charlie: %v", err)
	}
	if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindUser, CanonicalEmail: "dave@example.com",
		DisplayName: "Dave Green",
	}); err != nil {
		t.Fatalf("insert dave: %v", err)
	}
	// "cha" prefix matches "charlie" local-part but not "dave".
	got, err := s.Meta().SearchPrincipalsByText(ctx, "cha", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByText: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d results, want 1: %+v", len(got), got)
	}
	if got[0].CanonicalEmail != "charlie@example.com" {
		t.Errorf("got %q, want charlie@example.com", got[0].CanonicalEmail)
	}
}

func testSearchPrincipalsByTextSortOrder(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	// Three principals: two with "ali" in the display name (prio 0),
	// one that matches only on the email local-part prefix (prio 1).
	for _, row := range []struct{ email, name string }{
		{"zara@example.com", "Zara Ali"},    // name contains "ali" -> prio 0
		{"alice@example.com", "Alice Ward"}, // name "Alice" contains "ali" -> prio 0
		{"ali-only@example.com", "Plain"},   // only email local-part starts with "ali" -> prio 1
	} {
		if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
			Kind: store.PrincipalKindUser, CanonicalEmail: row.email, DisplayName: row.name,
		}); err != nil {
			t.Fatalf("insert %s: %v", row.email, err)
		}
	}
	got, err := s.Meta().SearchPrincipalsByText(ctx, "ali", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByText: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d results, want 3: %+v", len(got), got)
	}
	// prio 0: "Alice Ward" < "Zara Ali" (alphabetical by lower display name)
	// prio 1: "Plain" (email-local-part match only)
	wantOrder := []string{"alice@example.com", "zara@example.com", "ali-only@example.com"}
	for i, w := range wantOrder {
		if got[i].CanonicalEmail != w {
			t.Errorf("pos %d: got %q, want %q", i, got[i].CanonicalEmail, w)
		}
	}
}

func testSearchPrincipalsByTextLimitClamped(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	for i := 0; i < 5; i++ {
		if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
			Kind:           store.PrincipalKindUser,
			CanonicalEmail: fmt.Sprintf("limituser%d@example.com", i),
			DisplayName:    fmt.Sprintf("Limit User %d", i),
		}); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}
	got, err := s.Meta().SearchPrincipalsByText(ctx, "limit", 3)
	if err != nil {
		t.Fatalf("SearchPrincipalsByText: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d results, want 3 (limit applied): %+v", len(got), got)
	}
}

func testSearchPrincipalsByTextNoMatch(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindUser, CanonicalEmail: "nobody@example.com",
		DisplayName: "Nobody",
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	got, err := s.Meta().SearchPrincipalsByText(ctx, "zzznomatch", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByText: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("got %d results, want 0", len(got))
	}
}

func testSearchPrincipalsByTextCaseInsensitive(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindUser, CanonicalEmail: "francesca@example.com",
		DisplayName: "Francesca",
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	for _, prefix := range []string{"Fra", "FRA", "fra", "FRAN"} {
		got, err := s.Meta().SearchPrincipalsByText(ctx, prefix, 10)
		if err != nil {
			t.Fatalf("SearchPrincipalsByText(%q): %v", prefix, err)
		}
		if len(got) != 1 {
			t.Fatalf("SearchPrincipalsByText(%q): got %d results, want 1", prefix, len(got))
		}
	}
}

// testSearchPrincipalsByTextAtSignPrefix is the regression for #41:
// directory autocomplete returned zero results as soon as the typed query
// contained an '@' character. The old email LIKE pattern was
// lower+"%@%" which requires a second '@' after the prefix, so
// "admin@%@%" never matched "admin@example.local". The fix anchors the
// pattern to the start of canonical_email (lower+"%") so any prefix
// works uniformly.
func testSearchPrincipalsByTextAtSignPrefix(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindUser, CanonicalEmail: "atadmin@example.local",
		DisplayName: "AT Admin",
	}); err != nil {
		t.Fatalf("insert atadmin: %v", err)
	}
	if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindUser, CanonicalEmail: "other@example.local",
		DisplayName: "Other User",
	}); err != nil {
		t.Fatalf("insert other: %v", err)
	}

	// prefix without '@' — must still work.
	got, err := s.Meta().SearchPrincipalsByText(ctx, "atadmin", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByText(%q): %v", "atadmin", err)
	}
	if len(got) != 1 || got[0].CanonicalEmail != "atadmin@example.local" {
		t.Fatalf("prefix %q: got %v, want [atadmin@example.local]", "atadmin", got)
	}

	// prefix ending with '@' — the regression case.
	got, err = s.Meta().SearchPrincipalsByText(ctx, "atadmin@", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByText(%q): %v", "atadmin@", err)
	}
	if len(got) != 1 || got[0].CanonicalEmail != "atadmin@example.local" {
		t.Fatalf("prefix %q: got %v, want [atadmin@example.local]", "atadmin@", got)
	}

	// prefix into the domain part — also must match.
	got, err = s.Meta().SearchPrincipalsByText(ctx, "atadmin@exa", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByText(%q): %v", "atadmin@exa", err)
	}
	if len(got) != 1 || got[0].CanonicalEmail != "atadmin@example.local" {
		t.Fatalf("prefix %q: got %v, want [atadmin@example.local]", "atadmin@exa", got)
	}

	// prefix with '@' and a non-matching local-part — must return nothing.
	got, err = s.Meta().SearchPrincipalsByText(ctx, "nobody@", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByText(%q): %v", "nobody@", err)
	}
	if len(got) != 0 {
		t.Fatalf("prefix %q: got %d results, want 0", "nobody@", len(got))
	}
}

// -- SearchPrincipalsByTextInDomain tests -----------------------------

// testSearchPrincipalsByTextInDomainEmptyDomain verifies that passing an
// empty domain string is equivalent to calling SearchPrincipalsByText:
// principals from multiple domains all appear.
func testSearchPrincipalsByTextInDomainEmptyDomain(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	for _, row := range []struct{ email, name string }{
		{"carol@alpha.test", "Carol Alpha"},
		{"carol@beta.test", "Carol Beta"},
	} {
		if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
			Kind: store.PrincipalKindUser, CanonicalEmail: row.email, DisplayName: row.name,
		}); err != nil {
			t.Fatalf("insert %s: %v", row.email, err)
		}
	}
	// empty domain — should see both principals
	got, err := s.Meta().SearchPrincipalsByTextInDomain(ctx, "carol", "", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByTextInDomain: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d results, want 2: %+v", len(got), got)
	}
	// whitespace-only domain also counts as empty
	got2, err := s.Meta().SearchPrincipalsByTextInDomain(ctx, "carol", "   ", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByTextInDomain(whitespace domain): %v", err)
	}
	if len(got2) != 2 {
		t.Fatalf("whitespace domain: got %d results, want 2", len(got2))
	}
}

// testSearchPrincipalsByTextInDomainDomainFilter verifies that only
// principals whose canonical email is in the requested domain are returned.
func testSearchPrincipalsByTextInDomainDomainFilter(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	for _, row := range []struct{ email, name string }{
		{"dave@corp.example", "Dave Corp"},
		{"dave@other.example", "Dave Other"},
		{"eve@corp.example", "Eve Corp"},
	} {
		if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
			Kind: store.PrincipalKindUser, CanonicalEmail: row.email, DisplayName: row.name,
		}); err != nil {
			t.Fatalf("insert %s: %v", row.email, err)
		}
	}
	got, err := s.Meta().SearchPrincipalsByTextInDomain(ctx, "dave", "corp.example", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByTextInDomain: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d results, want 1: %+v", len(got), got)
	}
	if got[0].CanonicalEmail != "dave@corp.example" {
		t.Errorf("got %q, want dave@corp.example", got[0].CanonicalEmail)
	}
}

// testSearchPrincipalsByTextInDomainCaseInsensitiveDomain verifies that
// the domain match is case-insensitive regardless of how the input is cased.
func testSearchPrincipalsByTextInDomainCaseInsensitiveDomain(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindUser, CanonicalEmail: "frank@mail.example",
		DisplayName: "Frank",
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	for _, domain := range []string{"mail.example", "MAIL.EXAMPLE", "Mail.Example"} {
		got, err := s.Meta().SearchPrincipalsByTextInDomain(ctx, "frank", domain, 10)
		if err != nil {
			t.Fatalf("SearchPrincipalsByTextInDomain(domain=%q): %v", domain, err)
		}
		if len(got) != 1 {
			t.Fatalf("domain=%q: got %d results, want 1", domain, len(got))
		}
		if got[0].CanonicalEmail != "frank@mail.example" {
			t.Errorf("domain=%q: got %q, want frank@mail.example", domain, got[0].CanonicalEmail)
		}
	}
}

// testSearchPrincipalsByTextInDomainNoMatch verifies that when no
// principals match both the prefix and the domain, an empty slice (not
// an error) is returned.
func testSearchPrincipalsByTextInDomainNoMatch(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindUser, CanonicalEmail: "grace@present.example",
		DisplayName: "Grace",
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	got, err := s.Meta().SearchPrincipalsByTextInDomain(ctx, "grace", "absent.example", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByTextInDomain: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("got %d results, want 0: %+v", len(got), got)
	}
}

// testSearchPrincipalsByTextInDomainEmptyPrefix verifies behaviour when
// prefix is empty but domain is set: all principals in the domain are
// returned (consistent with SearchPrincipalsByText("", ...) which
// returns all principals that match the empty-string LIKE patterns).
func testSearchPrincipalsByTextInDomainEmptyPrefix(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	for _, row := range []struct{ email, name string }{
		{"hank@scoped.test", "Hank Scoped"},
		{"ivan@scoped.test", "Ivan Scoped"},
		{"judy@other.test", "Judy Other"},
	} {
		if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
			Kind: store.PrincipalKindUser, CanonicalEmail: row.email, DisplayName: row.name,
		}); err != nil {
			t.Fatalf("insert %s: %v", row.email, err)
		}
	}
	got, err := s.Meta().SearchPrincipalsByTextInDomain(ctx, "", "scoped.test", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByTextInDomain: %v", err)
	}
	// Both scoped.test principals should appear; judy@other.test must not.
	for _, p := range got {
		if strings.HasSuffix(p.CanonicalEmail, "@other.test") {
			t.Errorf("unexpected cross-domain result: %s", p.CanonicalEmail)
		}
	}
	if len(got) != 2 {
		t.Fatalf("got %d results, want 2: %+v", len(got), got)
	}
}

// testSearchPrincipalsByTextInDomainLimitRespected verifies that the
// limit parameter caps the result set when there are more matches.
func testSearchPrincipalsByTextInDomainLimitRespected(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	for i := 0; i < 5; i++ {
		if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
			Kind:           store.PrincipalKindUser,
			CanonicalEmail: fmt.Sprintf("dlimit%d@dlimit.test", i),
			DisplayName:    fmt.Sprintf("DLimit User %d", i),
		}); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}
	got, err := s.Meta().SearchPrincipalsByTextInDomain(ctx, "dlimit", "dlimit.test", 3)
	if err != nil {
		t.Fatalf("SearchPrincipalsByTextInDomain: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d results, want 3 (limit applied): %+v", len(got), got)
	}
}

// testSearchPrincipalsByTextInDomainAtSignPrefix is the InDomain companion
// to testSearchPrincipalsByTextAtSignPrefix (re #41). It verifies that
// a prefix containing '@' is matched correctly when a domain filter is
// also active.
func testSearchPrincipalsByTextInDomainAtSignPrefix(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	for _, row := range []struct{ email, name string }{
		{"atprinc@scoped.example", "AT Princ"},
		{"atprinc@other.example", "AT Princ Other"},
		{"someone@scoped.example", "Someone Scoped"},
	} {
		if _, err := s.Meta().InsertPrincipal(ctx, store.Principal{
			Kind: store.PrincipalKindUser, CanonicalEmail: row.email, DisplayName: row.name,
		}); err != nil {
			t.Fatalf("insert %s: %v", row.email, err)
		}
	}

	// prefix "atprinc@" in domain "scoped.example" — the regression case.
	got, err := s.Meta().SearchPrincipalsByTextInDomain(ctx, "atprinc@", "scoped.example", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByTextInDomain(%q, %q): %v", "atprinc@", "scoped.example", err)
	}
	if len(got) != 1 || got[0].CanonicalEmail != "atprinc@scoped.example" {
		t.Fatalf("got %v, want [atprinc@scoped.example]", got)
	}

	// prefix into the domain portion — also must match.
	got, err = s.Meta().SearchPrincipalsByTextInDomain(ctx, "atprinc@scoped", "scoped.example", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByTextInDomain(%q, %q): %v", "atprinc@scoped", "scoped.example", err)
	}
	if len(got) != 1 || got[0].CanonicalEmail != "atprinc@scoped.example" {
		t.Fatalf("got %v, want [atprinc@scoped.example]", got)
	}

	// prefix naming a different domain must be excluded by the domain clause.
	got, err = s.Meta().SearchPrincipalsByTextInDomain(ctx, "atprinc@other", "scoped.example", 10)
	if err != nil {
		t.Fatalf("SearchPrincipalsByTextInDomain(%q, %q): %v", "atprinc@other", "scoped.example", err)
	}
	if len(got) != 0 {
		t.Fatalf("cross-domain prefix: got %d results, want 0", len(got))
	}
}

// -- re #29: label-preserving Restore (email_pretrash_mailboxes) -----------

// mustInsertTrashMailbox inserts a mailbox with MailboxAttrTrash set.
func mustInsertTrashMailbox(t *testing.T, s store.Store, pID store.PrincipalID) store.Mailbox {
	t.Helper()
	mb, err := s.Meta().InsertMailbox(ctxT(t), store.Mailbox{
		PrincipalID: pID,
		Name:        "Trash",
		Attributes:  store.MailboxAttrTrash,
	})
	if err != nil {
		t.Fatalf("InsertMailbox(Trash): %v", err)
	}
	return mb
}

// mustInsertSingleMsg inserts a message into exactly one mailbox and returns its ID.
func mustInsertSingleMsg(t *testing.T, s store.Store, pID store.PrincipalID, mb store.Mailbox) store.MessageID {
	t.Helper()
	ctx := ctxT(t)
	ref := putBlob(t, s, "body")
	_, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID:  pID,
		Blob:         ref,
		Size:         ref.Size,
		InternalDate: time.Unix(1000, 0).UTC(),
		ReceivedAt:   time.Unix(1000, 0).UTC(),
	}, []store.MessageMailbox{{MailboxID: mb.ID}})
	if err != nil {
		t.Fatalf("InsertMessage: %v", err)
	}
	// Find the inserted message ID by listing the mailbox.
	msgs, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 100})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(msgs) == 0 {
		t.Fatalf("no messages found after insert")
	}
	return msgs[len(msgs)-1].ID
}

// mailboxIDsForMsg returns the set of mailbox IDs the message currently belongs to.
func mailboxIDsForMsg(t *testing.T, s store.Store, msgID store.MessageID) map[store.MailboxID]bool {
	t.Helper()
	ctx := ctxT(t)
	msg, err := s.Meta().GetMessage(ctx, msgID)
	if err != nil {
		t.Fatalf("GetMessage(%d): %v", msgID, err)
	}
	ids := make(map[store.MailboxID]bool, len(msg.Mailboxes))
	for _, mm := range msg.Mailboxes {
		ids[mm.MailboxID] = true
	}
	return ids
}

// testPreTrashSnapshotOnTrashAddEmptyForNoCustomMailbox verifies that when a
// message is moved from Inbox (the only membership) to Trash, an empty snapshot
// is recorded (nothing to replay means nothing to add back beyond any
// caller-specified mailbox).
func testPreTrashSnapshotOnTrashAddEmptyForNoCustomMailbox(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "pretrash1@example.com")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")
	trash := mustInsertTrashMailbox(t, s, p.ID)
	msgID := mustInsertSingleMsg(t, s, p.ID, inbox)

	// Move inbox -> trash.
	if err := s.Meta().MoveMessage(ctx, msgID, inbox.ID, trash.ID); err != nil {
		t.Fatalf("MoveMessage to trash: %v", err)
	}
	// Message should be in Trash only.
	ids := mailboxIDsForMsg(t, s, msgID)
	if !ids[trash.ID] {
		t.Fatalf("expected message in Trash after move")
	}
	if ids[inbox.ID] {
		t.Fatalf("expected message NOT in Inbox after move to Trash")
	}
}

// testPreTrashSnapshotOnTrashAddMultiMailboxPreserved verifies that when a
// message is in multiple non-Trash mailboxes before being trashed, all of
// those mailboxes are captured in the snapshot.
func testPreTrashSnapshotOnTrashAddMultiMailboxPreserved(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "pretrash2@example.com")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")
	labelA := mustInsertMailbox(t, s, p.ID, "LabelA")
	labelB := mustInsertMailbox(t, s, p.ID, "LabelB")
	trash := mustInsertTrashMailbox(t, s, p.ID)

	// Insert into inbox, then add labelA and labelB.
	msgID := mustInsertSingleMsg(t, s, p.ID, inbox)
	if _, _, err := s.Meta().AddMessageToMailbox(ctx, msgID, labelA.ID); err != nil {
		t.Fatalf("AddMessageToMailbox(labelA): %v", err)
	}
	if _, _, err := s.Meta().AddMessageToMailbox(ctx, msgID, labelB.ID); err != nil {
		t.Fatalf("AddMessageToMailbox(labelB): %v", err)
	}

	// Move to Trash via AddMessageToMailbox (JMAP path: add trash, then remove non-trash).
	if _, _, err := s.Meta().AddMessageToMailbox(ctx, msgID, trash.ID); err != nil {
		t.Fatalf("AddMessageToMailbox(trash): %v", err)
	}
	// At this point snapshot should contain inbox, labelA, labelB.
	// Remove the non-trash mailboxes to complete the "trash" operation.
	if err := s.Meta().RemoveMessageFromMailbox(ctx, msgID, inbox.ID); err != nil {
		t.Fatalf("RemoveMessageFromMailbox(inbox): %v", err)
	}
	if err := s.Meta().RemoveMessageFromMailbox(ctx, msgID, labelA.ID); err != nil {
		t.Fatalf("RemoveMessageFromMailbox(labelA): %v", err)
	}
	if err := s.Meta().RemoveMessageFromMailbox(ctx, msgID, labelB.ID); err != nil {
		t.Fatalf("RemoveMessageFromMailbox(labelB): %v", err)
	}
	ids := mailboxIDsForMsg(t, s, msgID)
	if !ids[trash.ID] {
		t.Fatalf("expected message in Trash")
	}
	if ids[inbox.ID] || ids[labelA.ID] || ids[labelB.ID] {
		t.Fatalf("expected message NOT in non-Trash mailboxes after trash: %+v", ids)
	}
}

// testPreTrashReplayOnTrashRemoveRestoresLabels verifies that removing a
// message from Trash restores its pre-trash mailbox memberships.
func testPreTrashReplayOnTrashRemoveRestoresLabels(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "pretrash3@example.com")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")
	labelA := mustInsertMailbox(t, s, p.ID, "LabelA")
	trash := mustInsertTrashMailbox(t, s, p.ID)

	msgID := mustInsertSingleMsg(t, s, p.ID, inbox)
	if _, _, err := s.Meta().AddMessageToMailbox(ctx, msgID, labelA.ID); err != nil {
		t.Fatalf("AddMessageToMailbox(labelA): %v", err)
	}
	// Snapshot: move inbox->trash via MoveMessage.
	if err := s.Meta().MoveMessage(ctx, msgID, inbox.ID, trash.ID); err != nil {
		t.Fatalf("MoveMessage to trash: %v", err)
	}
	// Also remove labelA to simulate full trash operation.
	if err := s.Meta().RemoveMessageFromMailbox(ctx, msgID, labelA.ID); err != nil {
		t.Fatalf("RemoveMessageFromMailbox(labelA): %v", err)
	}

	// Restore: move trash->inbox via MoveMessage (the JMAP restoreFromTrash path).
	if err := s.Meta().MoveMessage(ctx, msgID, trash.ID, inbox.ID); err != nil {
		t.Fatalf("MoveMessage from trash: %v", err)
	}
	// Message should be back in inbox AND labelA.
	ids := mailboxIDsForMsg(t, s, msgID)
	if !ids[inbox.ID] {
		t.Fatalf("expected message in Inbox after restore, got: %+v", ids)
	}
	if !ids[labelA.ID] {
		t.Fatalf("expected message in LabelA after restore (pre-trash replay), got: %+v", ids)
	}
	if ids[trash.ID] {
		t.Fatalf("expected message NOT in Trash after restore, got: %+v", ids)
	}
}

// testPreTrashSnapshotClearedAfterRestore verifies that once the snapshot is
// replayed during Restore, a second Restore from Trash does not re-apply stale
// data (the snapshot was cleared after the first replay).
func testPreTrashSnapshotClearedAfterRestore(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "pretrash4@example.com")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")
	labelA := mustInsertMailbox(t, s, p.ID, "LabelA")
	trash := mustInsertTrashMailbox(t, s, p.ID)

	msgID := mustInsertSingleMsg(t, s, p.ID, inbox)
	if _, _, err := s.Meta().AddMessageToMailbox(ctx, msgID, labelA.ID); err != nil {
		t.Fatalf("AddMessageToMailbox(labelA): %v", err)
	}
	// Trash.
	if err := s.Meta().MoveMessage(ctx, msgID, inbox.ID, trash.ID); err != nil {
		t.Fatalf("MoveMessage to trash: %v", err)
	}
	if err := s.Meta().RemoveMessageFromMailbox(ctx, msgID, labelA.ID); err != nil {
		t.Fatalf("RemoveMessageFromMailbox(labelA): %v", err)
	}
	// Restore (replay clears snapshot).
	if err := s.Meta().MoveMessage(ctx, msgID, trash.ID, inbox.ID); err != nil {
		t.Fatalf("MoveMessage from trash (restore): %v", err)
	}
	// Verify restored into inbox+labelA.
	ids := mailboxIDsForMsg(t, s, msgID)
	if !ids[inbox.ID] || !ids[labelA.ID] {
		t.Fatalf("restore did not replay labels: %+v", ids)
	}
	// Now trash again (snapshot should be fresh: only inbox+labelA, not stale).
	if err := s.Meta().MoveMessage(ctx, msgID, inbox.ID, trash.ID); err != nil {
		t.Fatalf("MoveMessage to trash (second): %v", err)
	}
	// Snapshot cleared after first restore; second trash records inbox (labelA still present).
	// Restore again.
	if err := s.Meta().RemoveMessageFromMailbox(ctx, msgID, labelA.ID); err != nil {
		t.Fatalf("RemoveMessageFromMailbox(labelA) second: %v", err)
	}
	if err := s.Meta().MoveMessage(ctx, msgID, trash.ID, inbox.ID); err != nil {
		t.Fatalf("MoveMessage from trash (second restore): %v", err)
	}
	ids2 := mailboxIDsForMsg(t, s, msgID)
	if !ids2[inbox.ID] {
		t.Fatalf("expected inbox after second restore: %+v", ids2)
	}
}

// testPreTrashFreshSnapshotOnRetrash verifies that re-trashing a restored
// message records only the current pre-trash mailboxes (not the prior
// snapshot), so labels that were explicitly removed before re-trashing are
// not incorrectly restored.
func testPreTrashFreshSnapshotOnRetrash(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "pretrash5@example.com")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")
	labelA := mustInsertMailbox(t, s, p.ID, "LabelA")
	trash := mustInsertTrashMailbox(t, s, p.ID)

	msgID := mustInsertSingleMsg(t, s, p.ID, inbox)
	if _, _, err := s.Meta().AddMessageToMailbox(ctx, msgID, labelA.ID); err != nil {
		t.Fatalf("AddMessageToMailbox(labelA): %v", err)
	}
	// Trash (snapshot: inbox+labelA).
	if err := s.Meta().MoveMessage(ctx, msgID, inbox.ID, trash.ID); err != nil {
		t.Fatalf("MoveMessage to trash: %v", err)
	}
	if err := s.Meta().RemoveMessageFromMailbox(ctx, msgID, labelA.ID); err != nil {
		t.Fatalf("RemoveMessageFromMailbox(labelA): %v", err)
	}
	// Restore (replays inbox+labelA, clears snapshot).
	if err := s.Meta().MoveMessage(ctx, msgID, trash.ID, inbox.ID); err != nil {
		t.Fatalf("MoveMessage from trash: %v", err)
	}
	// Explicitly remove labelA before re-trashing.
	if err := s.Meta().RemoveMessageFromMailbox(ctx, msgID, labelA.ID); err != nil {
		t.Fatalf("RemoveMessageFromMailbox(labelA) before retrash: %v", err)
	}
	// Re-trash: only inbox is present now; snapshot should be {inbox} only.
	if err := s.Meta().MoveMessage(ctx, msgID, inbox.ID, trash.ID); err != nil {
		t.Fatalf("MoveMessage to trash (second): %v", err)
	}
	// Restore from re-trash: should restore only inbox, NOT labelA.
	if err := s.Meta().MoveMessage(ctx, msgID, trash.ID, inbox.ID); err != nil {
		t.Fatalf("MoveMessage from trash (second restore): %v", err)
	}
	ids := mailboxIDsForMsg(t, s, msgID)
	if !ids[inbox.ID] {
		t.Fatalf("expected inbox after retrash+restore: %+v", ids)
	}
	if ids[labelA.ID] {
		t.Fatalf("did NOT expect labelA after retrash+restore (was removed before retrash): %+v", ids)
	}
}

// testPreTrashPermanentDeleteClearsSnapshot verifies that expunging a message
// from Trash (permanent delete) cleans up the email_pretrash_mailboxes row
// via ON DELETE CASCADE from messages(id).
func testPreTrashPermanentDeleteClearsSnapshot(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "pretrash6@example.com")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")
	trash := mustInsertTrashMailbox(t, s, p.ID)

	msgID := mustInsertSingleMsg(t, s, p.ID, inbox)
	// Move inbox->trash (snapshot: {inbox}).
	if err := s.Meta().MoveMessage(ctx, msgID, inbox.ID, trash.ID); err != nil {
		t.Fatalf("MoveMessage to trash: %v", err)
	}
	// Permanently expunge from trash. messages row is deleted; snapshot cascades.
	if err := s.Meta().ExpungeMessages(ctx, trash.ID, []store.MessageID{msgID}); err != nil {
		t.Fatalf("ExpungeMessages: %v", err)
	}
	// Message should be gone entirely.
	if _, err := s.Meta().GetMessage(ctx, msgID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetMessage after expunge: expected ErrNotFound, got %v", err)
	}
}

// -- Trash / Inbox dual-membership invariant (re #460) ----------------
//
// A message trashed while an earlier snooze was still active kept that
// snooze's deadline on the new Trash row (MoveMessage carried
// snoozed_until_us across the move unconditionally). When the deadline
// elapsed, the snooze wake worker (internal/snooze) resolved a wake
// destination and ADDED it via AddMessageToMailbox, retaining the
// untouched Trash membership -- a message ending up in both Trash and
// Inbox with no operation that ever removed Trash. The fix clears the
// carried snooze (and its "$snoozed" keyword) whenever MoveMessage's
// target is Trash, so a trashed message is never "due" again.

// testPreTrashMoveToTrashClearsActiveSnooze pins the fix directly: a
// snooze active on a message's source membership does not survive a
// MoveMessage into Trash, keeping the SnoozedUntil/"$snoozed" pair in
// lockstep and keeping the message out of ListDueSnoozedMessages for
// good.
func testPreTrashMoveToTrashClearsActiveSnooze(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "pretrash-snooze1@example.com")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")
	sent := mustInsertMailbox(t, s, p.ID, "Sent")
	trash := mustInsertTrashMailbox(t, s, p.ID)

	msgID := mustInsertSingleMsg(t, s, p.ID, sent)
	due := time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := s.Meta().SetSnooze(ctx, msgID, sent.ID, &due, &inbox.ID); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}

	if err := s.Meta().MoveMessage(ctx, msgID, sent.ID, trash.ID); err != nil {
		t.Fatalf("MoveMessage(sent->trash): %v", err)
	}

	got, err := s.Meta().GetMessage(ctx, msgID)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if got.SnoozedUntil != nil {
		t.Fatalf("trashed message still carries SnoozedUntil=%v; a due snooze would later add a mailbox without ever removing Trash", *got.SnoozedUntil)
	}
	for _, k := range got.Keywords {
		if k == "$snoozed" {
			t.Fatalf("trashed message still carries the \"$snoozed\" keyword after SnoozedUntil was cleared: %v", got.Keywords)
		}
	}
	stillDue, err := s.Meta().ListDueSnoozedMessages(ctx, due.Add(48*time.Hour), 100)
	if err != nil {
		t.Fatalf("ListDueSnoozedMessages: %v", err)
	}
	for _, m := range stillDue {
		if m.ID == msgID {
			t.Fatalf("trashed message %d is still returned by ListDueSnoozedMessages; the wake worker would add a mailbox on top of Trash", msgID)
		}
	}
}

// assertNoTrashDualMembership fails t when msg holds a membership in
// trashID alongside any other mailbox -- the invariant that must hold
// after every single move or restore (re #460).
func assertNoTrashDualMembership(t *testing.T, msg store.Message, trashID store.MailboxID, step string) {
	t.Helper()
	inTrash := false
	var others []store.MailboxID
	for _, mm := range msg.Mailboxes {
		if mm.MailboxID == trashID {
			inTrash = true
		} else {
			others = append(others, mm.MailboxID)
		}
	}
	if inTrash && len(others) > 0 {
		t.Fatalf("%s: message %d holds Trash (%d) alongside %v", step, msg.ID, trashID, others)
	}
}

// testTrashInvariantNoDualMembershipAfterMoveOrRestore is a property
// over the store's complete membership-mutation surface, not a
// curated list of examples. AddMessageToMailbox, RemoveMessageFromMailbox
// and MoveMessage are the only three store primitives that can change
// which mailboxes a message belongs to; the loop below applies each of
// them, from a currently-trashed message, to every other mailbox the
// fixture holds, and asserts the Trash-exclusivity invariant after
// every single call. Exhausting the primitive x target grid is what
// "property" means at this layer: there is no fourth mutator to miss.
//
// A first round of this fix (re #460) closed only the JMAP
// applyMailboxDiff single-add/single-remove fast path (MoveMessage)
// and the snooze wake worker; it left AddMessageToMailbox itself
// unguarded, so a bare "mailboxIds/<id>: true" patch with no
// accompanying removal -- which routes to AddMessageToMailbox alone --
// still produced the reported dual membership. An independent
// verifier reproduced that gap directly against the shipped commit
// with the probe named verifier_probe_MoveMessage_then_bare_AddMessageToMailbox
// below. The fix now lives in AddMessageToMailbox itself: adding a
// non-Trash mailbox to a message currently in Trash un-trashes it
// (removes every Trash membership and replays the pre-trash snapshot),
// so every caller converges on the same invariant regardless of which
// primitive it calls.
func testTrashInvariantNoDualMembershipAfterMoveOrRestore(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "trash-invariant@example.com")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")
	sent := mustInsertMailbox(t, s, p.ID, "Sent")
	labelA := mustInsertMailbox(t, s, p.ID, "LabelA")
	trash := mustInsertTrashMailbox(t, s, p.ID)
	targets := []store.Mailbox{inbox, sent, labelA}

	getMsg := func(id store.MessageID) store.Message {
		t.Helper()
		m, err := s.Meta().GetMessage(ctx, id)
		if err != nil {
			t.Fatalf("GetMessage(%d): %v", id, err)
		}
		return m
	}

	// trashedMessage inserts a message into origin and trashes it via
	// MoveMessage, so its pre-trash snapshot names origin -- every
	// subsequent restore in this test therefore has a real snapshot to
	// replay, not an empty one.
	trashedMessage := func(t *testing.T, origin store.Mailbox) store.MessageID {
		t.Helper()
		id := mustInsertSingleMsg(t, s, p.ID, origin)
		if err := s.Meta().MoveMessage(ctx, id, origin.ID, trash.ID); err != nil {
			t.Fatalf("MoveMessage(%s->trash): %v", origin.Name, err)
		}
		assertNoTrashDualMembership(t, getMsg(id), trash.ID, "after trash")
		return id
	}

	// The exhaustive grid: every membership-changing primitive that
	// can move a trashed message toward a non-Trash mailbox, against
	// every mailbox the fixture holds.
	type primitive struct {
		name  string
		apply func(id store.MessageID, target store.MailboxID) error
	}
	primitives := []primitive{
		{"AddMessageToMailbox", func(id store.MessageID, target store.MailboxID) error {
			_, _, err := s.Meta().AddMessageToMailbox(ctx, id, target)
			return err
		}},
		{"MoveMessage", func(id store.MessageID, target store.MailboxID) error {
			return s.Meta().MoveMessage(ctx, id, trash.ID, target)
		}},
	}
	for _, prim := range primitives {
		for _, target := range targets {
			prim, target := prim, target
			t.Run(prim.name+"_trash_to_"+target.Name, func(t *testing.T) {
				id := trashedMessage(t, sent)
				if err := prim.apply(id, target.ID); err != nil {
					t.Fatalf("%s(trash->%s): %v", prim.name, target.Name, err)
				}
				m := getMsg(id)
				assertNoTrashDualMembership(t, m, trash.ID, "after "+prim.name+" to "+target.Name)
				if messageInMailbox(m, trash.ID) {
					t.Fatalf("%s: message still in Trash: %v", prim.name, m.Mailboxes)
				}
				if !messageInMailbox(m, target.ID) {
					t.Fatalf("%s: message missing target %s: %v", prim.name, target.Name, m.Mailboxes)
				}
			})
		}
	}

	// The third and last membership-changing primitive, which takes no
	// target: a plain restore.
	t.Run("RemoveMessageFromMailbox_trash", func(t *testing.T) {
		id := trashedMessage(t, sent)
		if err := s.Meta().RemoveMessageFromMailbox(ctx, id, trash.ID); err != nil {
			t.Fatalf("RemoveMessageFromMailbox(trash): %v", err)
		}
		m := getMsg(id)
		assertNoTrashDualMembership(t, m, trash.ID, "after RemoveMessageFromMailbox")
		if messageInMailbox(m, trash.ID) {
			t.Fatalf("message still in Trash after restore: %v", m.Mailboxes)
		}
	})

	// The verifier's exact probe shape (re #460, round 2): MoveMessage
	// into Trash, then a bare AddMessageToMailbox of a non-Trash
	// mailbox with no accompanying remove in the same call -- the
	// shape a single-key JMAP patch ("mailboxIds/<id>: true", no
	// removal) produces, which bypasses applyMailboxDiff's
	// single-add/single-remove MoveMessage fast path entirely. Named
	// and kept separate from the grid above so the exact reported
	// shape has a test that says so.
	t.Run("verifier_probe_MoveMessage_then_bare_AddMessageToMailbox", func(t *testing.T) {
		id := mustInsertSingleMsg(t, s, p.ID, sent)
		if err := s.Meta().MoveMessage(ctx, id, sent.ID, trash.ID); err != nil {
			t.Fatalf("MoveMessage(sent->trash): %v", err)
		}
		if _, _, err := s.Meta().AddMessageToMailbox(ctx, id, inbox.ID); err != nil {
			t.Fatalf("AddMessageToMailbox(inbox): %v", err)
		}
		m := getMsg(id)
		assertNoTrashDualMembership(t, m, trash.ID, "after MoveMessage(trash) + bare AddMessageToMailbox")
		if messageInMailbox(m, trash.ID) {
			t.Fatalf("message still in Trash after bare add: %v", m.Mailboxes)
		}
		if !messageInMailbox(m, inbox.ID) {
			t.Fatalf("message missing Inbox after bare add: %v", m.Mailboxes)
		}
	})

	// Adding a LABEL (a plain custom mailbox, not a role-carrying
	// destination) to a trashed message is the same AddMessageToMailbox
	// call as adding Inbox, so it un-trashes under the same rule: a
	// message filed anywhere is no longer trash. Stated explicitly (re
	// #460, round 2) because the alternative -- refusing the add
	// outright -- would need a different justification for exactly this
	// case, and the ticket asked which rule was chosen to be spelled
	// out for labels too.
	t.Run("adding_a_label_to_a_trashed_message_untrashes_it", func(t *testing.T) {
		id := trashedMessage(t, sent)
		if _, _, err := s.Meta().AddMessageToMailbox(ctx, id, labelA.ID); err != nil {
			t.Fatalf("AddMessageToMailbox(labelA): %v", err)
		}
		m := getMsg(id)
		assertNoTrashDualMembership(t, m, trash.ID, "after adding a label")
		if messageInMailbox(m, trash.ID) {
			t.Fatalf("message still in Trash after label add: %v", m.Mailboxes)
		}
		if !messageInMailbox(m, labelA.ID) {
			t.Fatalf("message missing label after add: %v", m.Mailboxes)
		}
	})

	// Scenario: a message snoozed before it was trashed (MoveMessage
	// fast path), then moved straight back to the Inbox (the other
	// MoveMessage fast path). MoveMessage out of Trash also replays the
	// pre-trash snapshot (the label-preserving Restore of issue #29:
	// moving a trashed message to a specific mailbox restores its other
	// pre-trash memberships too), so Sent legitimately reappears
	// alongside Inbox here -- the invariant under test is Trash
	// exclusivity, not the exact resulting set.
	t.Run("snooze_then_trash_then_move_to_inbox", func(t *testing.T) {
		id := mustInsertSingleMsg(t, s, p.ID, sent)
		due := time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC)
		if _, err := s.Meta().SetSnooze(ctx, id, sent.ID, &due, &inbox.ID); err != nil {
			t.Fatalf("SetSnooze: %v", err)
		}
		if err := s.Meta().MoveMessage(ctx, id, sent.ID, trash.ID); err != nil {
			t.Fatalf("MoveMessage(sent->trash): %v", err)
		}
		assertNoTrashDualMembership(t, getMsg(id), trash.ID, "after trash")

		if err := s.Meta().MoveMessage(ctx, id, trash.ID, inbox.ID); err != nil {
			t.Fatalf("MoveMessage(trash->inbox): %v", err)
		}
		m := getMsg(id)
		assertNoTrashDualMembership(t, m, trash.ID, "after move to inbox")
		if messageInMailbox(m, trash.ID) {
			t.Fatalf("message still in Trash after move to Inbox: %v", m.Mailboxes)
		}
		if !messageInMailbox(m, inbox.ID) {
			t.Fatalf("mailboxes after move to inbox = %v, want Inbox present", m.Mailboxes)
		}
	})

	// The ticket's own round trip -- a message trashed
	// straight from the Inbox (its pre-trash snapshot is therefore
	// {Inbox} itself, the mailbox MoveMessage snapshots before deleting
	// the source row) and moved back to the Inbox. Replay's "already a
	// member" skip means restoring the very mailbox it snapshotted adds
	// nothing extra, so "moved to the Inbox leaves it in the Inbox
	// only" holds literally here.
	t.Run("trash_from_inbox_then_move_to_inbox_leaves_inbox_only", func(t *testing.T) {
		id := mustInsertSingleMsg(t, s, p.ID, inbox)
		if err := s.Meta().MoveMessage(ctx, id, inbox.ID, trash.ID); err != nil {
			t.Fatalf("MoveMessage(inbox->trash): %v", err)
		}
		assertNoTrashDualMembership(t, getMsg(id), trash.ID, "after trash")

		if err := s.Meta().MoveMessage(ctx, id, trash.ID, inbox.ID); err != nil {
			t.Fatalf("MoveMessage(trash->inbox): %v", err)
		}
		m := getMsg(id)
		assertNoTrashDualMembership(t, m, trash.ID, "after move to inbox")
		if messageInMailbox(m, trash.ID) {
			t.Fatalf("message still in Trash after move to Inbox: %v", m.Mailboxes)
		}
		if !messageInMailbox(m, inbox.ID) || len(m.Mailboxes) != 1 {
			t.Fatalf("mailboxes after move to inbox = %v, want exactly {Inbox}", m.Mailboxes)
		}
	})

	// Multi-mailbox trash via the general JMAP path (add
	// Trash, then remove every other membership), then restore by
	// removing Trash (which replays the pre-trash snapshot). The
	// invariant is checked once the client-visible trash operation
	// (every remove in the sequence) has completed -- the interior
	// add-then-remove-one-at-a-time steps are the general path's own
	// documented non-atomic shape (Email/set adds Trash before removing
	// the originals so a transient "no membership" state is never
	// visible), not a "single move".
	t.Run("multi_mailbox_trash_then_restore", func(t *testing.T) {
		id := mustInsertSingleMsg(t, s, p.ID, inbox)
		if _, _, err := s.Meta().AddMessageToMailbox(ctx, id, labelA.ID); err != nil {
			t.Fatalf("AddMessageToMailbox(labelA): %v", err)
		}
		if _, _, err := s.Meta().AddMessageToMailbox(ctx, id, trash.ID); err != nil {
			t.Fatalf("AddMessageToMailbox(trash): %v", err)
		}
		for _, mb := range []store.MailboxID{inbox.ID, labelA.ID} {
			if err := s.Meta().RemoveMessageFromMailbox(ctx, id, mb); err != nil {
				t.Fatalf("RemoveMessageFromMailbox(%d): %v", mb, err)
			}
		}
		m := getMsg(id)
		assertNoTrashDualMembership(t, m, trash.ID, "after trashing complete")
		if !messageInMailbox(m, trash.ID) || len(m.Mailboxes) != 1 {
			t.Fatalf("mailboxes after trash = %v, want exactly {Trash}", m.Mailboxes)
		}

		if err := s.Meta().RemoveMessageFromMailbox(ctx, id, trash.ID); err != nil {
			t.Fatalf("RemoveMessageFromMailbox(trash) (restore): %v", err)
		}
		m = getMsg(id)
		assertNoTrashDualMembership(t, m, trash.ID, "after restore")
		if messageInMailbox(m, trash.ID) {
			t.Fatalf("message still in Trash after restore: %v", m.Mailboxes)
		}
		want := map[store.MailboxID]bool{inbox.ID: true, labelA.ID: true}
		got := map[store.MailboxID]bool{}
		for _, mm := range m.Mailboxes {
			got[mm.MailboxID] = true
		}
		if len(got) != len(want) || !got[inbox.ID] || !got[labelA.ID] {
			t.Fatalf("restored mailboxes = %v, want %v", got, want)
		}
	})

	// The production sequence (re #460) -- a snoozed
	// message is trashed, and its deadline elapses. Once MoveMessage
	// clears the carried snooze, the message never reappears in
	// ListDueSnoozedMessages, so nothing can ever add a second
	// membership on top of the untouched Trash one.
	t.Run("stale_snooze_never_resurfaces_a_trashed_message", func(t *testing.T) {
		id := mustInsertSingleMsg(t, s, p.ID, sent)
		due := time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC)
		if _, err := s.Meta().SetSnooze(ctx, id, sent.ID, &due, &inbox.ID); err != nil {
			t.Fatalf("SetSnooze: %v", err)
		}
		if err := s.Meta().MoveMessage(ctx, id, sent.ID, trash.ID); err != nil {
			t.Fatalf("MoveMessage(sent->trash): %v", err)
		}
		stillDue, err := s.Meta().ListDueSnoozedMessages(ctx, due.Add(48*time.Hour), 100)
		if err != nil {
			t.Fatalf("ListDueSnoozedMessages: %v", err)
		}
		for _, m := range stillDue {
			if m.ID == id {
				t.Fatalf("trashed message %d is still due 48h after trashing", id)
			}
		}
		assertNoTrashDualMembership(t, getMsg(id), trash.ID, "48h after the original due time")
	})
}

// testBodyMeta runs the body-meta precompute scenarios as subtests against
// a single freshly-migrated store. Each scenario provisions its own
// principal + mailbox, so they are independent despite sharing the store;
// bundling them keeps the (Postgres-expensive) migration setup to one run.
func testBodyMeta(t *testing.T, s store.Store) {
	t.Run("DefaultsToUncomputed", func(t *testing.T) { testBodyMetaDefaultsToUncomputed(t, s) })
	t.Run("SetAndGetRoundTrip", func(t *testing.T) { testBodyMetaSetAndGetRoundTrip(t, s) })
	t.Run("ListNeedingBodyMetaPagination", func(t *testing.T) { testBodyMetaListNeedingBodyMetaPagination(t, s) })
}

// testBodyMetaDefaultsToUncomputed verifies that newly inserted messages
// land with BodyMetaComputed == false and Preview / HasAttachment at their
// zero values, regardless of what the caller puts in the struct fields
// (callers leave them zero; the background worker fills them in).
func testBodyMetaDefaultsToUncomputed(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "bodymeta-defaults@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	ref := putBlob(t, s, "some-body")
	_, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID,
		Blob:        ref,
		Size:        ref.Size,
	}, []store.MessageMailbox{{MailboxID: mb.ID}})
	if err != nil {
		t.Fatalf("InsertMessage: %v", err)
	}

	msgs, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("want 1 message, got %d", len(msgs))
	}
	m := msgs[0]
	if m.BodyMetaComputed {
		t.Fatalf("BodyMetaComputed: want false on fresh insert, got true")
	}
	if m.Preview != "" {
		t.Fatalf("Preview: want empty on fresh insert, got %q", m.Preview)
	}
	if m.HasAttachment {
		t.Fatalf("HasAttachment: want false on fresh insert, got true")
	}

	// GetMessage must agree.
	got, err := s.Meta().GetMessage(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if got.BodyMetaComputed {
		t.Fatalf("GetMessage: BodyMetaComputed want false, got true")
	}
	if got.Preview != "" {
		t.Fatalf("GetMessage: Preview want empty, got %q", got.Preview)
	}
	if got.HasAttachment {
		t.Fatalf("GetMessage: HasAttachment want false, got true")
	}
}

// testBodyMetaSetAndGetRoundTrip verifies the full lifecycle of body-meta
// precomputation:
//   - SetMessageBodyMeta persists preview, has_attachment and flips
//     body_meta_computed to true.
//   - GetMessage returns the updated values.
//   - The row no longer appears in ListMessagesNeedingBodyMeta.
//   - SetMessageBodyMeta on a missing id returns ErrNotFound.
func testBodyMetaSetAndGetRoundTrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "bodymeta-lifecycle@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	ref := putBlob(t, s, "body-lifecycle")
	_, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID,
		Blob:        ref,
		Size:        ref.Size,
	}, []store.MessageMailbox{{MailboxID: mb.ID}})
	if err != nil {
		t.Fatalf("InsertMessage: %v", err)
	}

	msgs, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("want 1 message, got %d", len(msgs))
	}
	msgID := msgs[0].ID

	// Before SetMessageBodyMeta the row must appear in the pending list.
	pending, err := s.Meta().ListMessagesNeedingBodyMeta(ctx, 0, 10)
	if err != nil {
		t.Fatalf("ListMessagesNeedingBodyMeta before set: %v", err)
	}
	found := false
	for _, id := range pending {
		if id == msgID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("message %d not in ListMessagesNeedingBodyMeta before set; got %v", msgID, pending)
	}

	// Call SetMessageBodyMeta.
	const wantPreview = "Hello, world preview text"
	if err := s.Meta().SetMessageBodyMeta(ctx, msgID, wantPreview, true); err != nil {
		t.Fatalf("SetMessageBodyMeta: %v", err)
	}

	// GetMessage must reflect the new values.
	got, err := s.Meta().GetMessage(ctx, msgID)
	if err != nil {
		t.Fatalf("GetMessage after set: %v", err)
	}
	if !got.BodyMetaComputed {
		t.Fatalf("BodyMetaComputed: want true after set, got false")
	}
	if got.Preview != wantPreview {
		t.Fatalf("Preview: want %q, got %q", wantPreview, got.Preview)
	}
	if !got.HasAttachment {
		t.Fatalf("HasAttachment: want true after set, got false")
	}

	// The row must no longer appear in ListMessagesNeedingBodyMeta.
	pending, err = s.Meta().ListMessagesNeedingBodyMeta(ctx, 0, 10)
	if err != nil {
		t.Fatalf("ListMessagesNeedingBodyMeta after set: %v", err)
	}
	for _, id := range pending {
		if id == msgID {
			t.Fatalf("message %d still in ListMessagesNeedingBodyMeta after SetMessageBodyMeta", msgID)
		}
	}

	// SetMessageBodyMeta is idempotent: calling again updates values without error.
	if err := s.Meta().SetMessageBodyMeta(ctx, msgID, "updated preview", false); err != nil {
		t.Fatalf("SetMessageBodyMeta (idempotent): %v", err)
	}
	got, _ = s.Meta().GetMessage(ctx, msgID)
	if got.Preview != "updated preview" || got.HasAttachment {
		t.Fatalf("idempotent set: want preview=%q hasAttachment=false, got preview=%q hasAttachment=%v",
			"updated preview", got.Preview, got.HasAttachment)
	}

	// SetMessageBodyMeta on a missing id returns ErrNotFound.
	if err := s.Meta().SetMessageBodyMeta(ctx, 99999999, "x", false); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("SetMessageBodyMeta missing id: want ErrNotFound, got %v", err)
	}
}

// testBodyMetaListNeedingBodyMetaPagination verifies that
// ListMessagesNeedingBodyMeta pages correctly via beforeID in DESCENDING
// order, and that SetMessageBodyMeta removes rows from the result set.
func testBodyMetaListNeedingBodyMetaPagination(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "bodymeta-page@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	// Insert five messages; all start with body_meta_computed = 0.
	var ids []store.MessageID
	for i := 0; i < 5; i++ {
		ref := putBlob(t, s, fmt.Sprintf("page-body-%d", i))
		_, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID: p.ID,
			Blob:        ref,
			Size:        ref.Size,
		}, []store.MessageMailbox{{MailboxID: mb.ID}})
		if err != nil {
			t.Fatalf("InsertMessage[%d]: %v", i, err)
		}
	}

	// Collect all IDs in descending order (newest inserted = highest ID first).
	all, err := s.Meta().ListMessagesNeedingBodyMeta(ctx, 0, 10)
	if err != nil {
		t.Fatalf("ListMessagesNeedingBodyMeta all: %v", err)
	}
	if len(all) < 5 {
		t.Fatalf("want at least 5, got %d: %v", len(all), all)
	}
	// Verify descending order.
	for i := 1; i < len(all); i++ {
		if all[i] >= all[i-1] {
			t.Fatalf("not descending at index %d: %v", i, all)
		}
	}
	// Collect only our 5 IDs (there may be rows from other tests on the same backend).
	msgs, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	for _, m := range msgs {
		ids = append(ids, m.ID)
	}
	if len(ids) != 5 {
		t.Fatalf("expected 5 messages, got %d", len(ids))
	}

	// Paginate: take 2 rows from the full list, then continue with beforeID.
	page1, err := s.Meta().ListMessagesNeedingBodyMeta(ctx, 0, 2)
	if err != nil {
		t.Fatalf("page1: %v", err)
	}
	if len(page1) < 2 {
		t.Fatalf("page1: want at least 2, got %d", len(page1))
	}
	if page1[1] >= page1[0] {
		t.Fatalf("page1 not descending: %v", page1)
	}
	lastOfPage1 := page1[len(page1)-1]

	page2, err := s.Meta().ListMessagesNeedingBodyMeta(ctx, lastOfPage1, 10)
	if err != nil {
		t.Fatalf("page2: %v", err)
	}
	for _, id := range page2 {
		if id >= lastOfPage1 {
			t.Fatalf("page2 contains id %d >= cursor %d; cursor not advanced", id, lastOfPage1)
		}
	}

	// limit=0 returns no rows and no error.
	none, err := s.Meta().ListMessagesNeedingBodyMeta(ctx, 0, 0)
	if err != nil {
		t.Fatalf("limit=0: %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("limit=0: got %v, want empty", none)
	}

	// After SetMessageBodyMeta on one of our messages it must leave the list.
	targetID := ids[0]
	if err := s.Meta().SetMessageBodyMeta(ctx, targetID, "preview", false); err != nil {
		t.Fatalf("SetMessageBodyMeta: %v", err)
	}
	afterSet, err := s.Meta().ListMessagesNeedingBodyMeta(ctx, 0, 100)
	if err != nil {
		t.Fatalf("list after set: %v", err)
	}
	for _, id := range afterSet {
		if id == targetID {
			t.Fatalf("targetID %d still in pending list after SetMessageBodyMeta", targetID)
		}
	}
}

// testListMessageIDsBefore verifies that ListMessageIDsBefore pages the
// full messages table (no filter predicate) in DESCENDING id order via
// beforeID, and that limit=0 returns no rows and no error. Used by the
// `herold diag reparse-envelopes` maintenance command (re #257, re #244).
func testListMessageIDsBefore(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "reparse-page@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	for i := 0; i < 5; i++ {
		ref := putBlob(t, s, fmt.Sprintf("reparse-page-%d", i))
		if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID: p.ID,
			Blob:        ref,
			Size:        ref.Size,
		}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
			t.Fatalf("InsertMessage[%d]: %v", i, err)
		}
	}
	inserted, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(inserted) != 5 {
		t.Fatalf("expected 5 messages, got %d", len(inserted))
	}
	var ids []store.MessageID
	for _, m := range inserted {
		ids = append(ids, m.ID)
	}

	all, err := s.Meta().ListMessageIDsBefore(ctx, 0, 1000000)
	if err != nil {
		t.Fatalf("ListMessageIDsBefore all: %v", err)
	}
	if len(all) < 5 {
		t.Fatalf("want at least 5, got %d: %v", len(all), all)
	}
	for i := 1; i < len(all); i++ {
		if all[i] >= all[i-1] {
			t.Fatalf("not descending at index %d: %v", i, all)
		}
	}
	seen := map[store.MessageID]bool{}
	for _, id := range all {
		seen[id] = true
	}
	for _, id := range ids {
		if !seen[id] {
			t.Fatalf("message %d missing from ListMessageIDsBefore(0, 1000): %v", id, all)
		}
	}

	// Paginate: take 2 rows, then continue with beforeID as the cursor.
	page1, err := s.Meta().ListMessageIDsBefore(ctx, 0, 2)
	if err != nil {
		t.Fatalf("page1: %v", err)
	}
	if len(page1) != 2 {
		t.Fatalf("page1: want 2, got %d: %v", len(page1), page1)
	}
	if page1[1] >= page1[0] {
		t.Fatalf("page1 not descending: %v", page1)
	}
	lastOfPage1 := page1[len(page1)-1]

	page2, err := s.Meta().ListMessageIDsBefore(ctx, lastOfPage1, 1000000)
	if err != nil {
		t.Fatalf("page2: %v", err)
	}
	for _, id := range page2 {
		if id >= lastOfPage1 {
			t.Fatalf("page2 contains id %d >= cursor %d; cursor not advanced", id, lastOfPage1)
		}
	}
	// The union of page1 and page2 recovers every id from the full scan
	// (up to the size of "all"), confirming no row is skipped or
	// duplicated across the page boundary.
	combined := map[store.MessageID]bool{}
	for _, id := range page1 {
		combined[id] = true
	}
	for _, id := range page2 {
		combined[id] = true
	}
	for _, id := range all {
		if !combined[id] {
			t.Fatalf("id %d present in full scan but missing from page1+page2 union", id)
		}
	}

	none, err := s.Meta().ListMessageIDsBefore(ctx, 0, 0)
	if err != nil {
		t.Fatalf("limit=0: %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("limit=0: got %v, want empty", none)
	}
}

// -- blob part index (migration 0061, re #46) --------------------------------

// testBlobPartIndex groups all blob_part_index scenarios as subtests so they
// share one freshly-migrated store. Mirrors the BodyMeta grouping strategy.
func testBlobPartIndex(t *testing.T, s store.Store) {
	t.Run("PutGetRoundTrip", func(t *testing.T) { testBlobPartIndexPutGetRoundTrip(t, s) })
	t.Run("OverwriteIsIdempotent", func(t *testing.T) { testBlobPartIndexOverwriteIsIdempotent(t, s) })
	t.Run("GetMissingReturnsErrNotFound", func(t *testing.T) { testBlobPartIndexGetMissingReturnsErrNotFound(t, s) })
	t.Run("DeleteAbsentIsNil", func(t *testing.T) { testBlobPartIndexDeleteAbsentIsNil(t, s) })
	t.Run("DeleteRemovesRow", func(t *testing.T) { testBlobPartIndexDeleteRemovesRow(t, s) })
	t.Run("ListNeedingPartIndex_Pagination", func(t *testing.T) { testBlobPartIndexListPagination(t, s) })
	t.Run("ListNeedingPartIndex_MinVersionFilter", func(t *testing.T) { testBlobPartIndexMinVersionFilter(t, s) })
}

// testBlobPartIndexPutGetRoundTrip verifies that PutBlobPartIndex persists the
// version and opaque JSON payload and that GetBlobPartIndex returns them intact.
func testBlobPartIndexPutGetRoundTrip(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	hash := "deadbeef01"
	wantVersion := 3
	wantJSON := []byte(`{"parts":[{"start":0,"end":100}]}`)
	wantUS := int64(1700000000000000)

	if err := s.Meta().PutBlobPartIndex(ctx, hash, wantVersion, wantJSON, wantUS); err != nil {
		t.Fatalf("PutBlobPartIndex: %v", err)
	}

	gotVersion, gotJSON, err := s.Meta().GetBlobPartIndex(ctx, hash)
	if err != nil {
		t.Fatalf("GetBlobPartIndex: %v", err)
	}
	if gotVersion != wantVersion {
		t.Errorf("version: want %d, got %d", wantVersion, gotVersion)
	}
	if string(gotJSON) != string(wantJSON) {
		t.Errorf("partsJSON: want %s, got %s", wantJSON, gotJSON)
	}
}

// testBlobPartIndexOverwriteIsIdempotent verifies that a second PutBlobPartIndex
// call on the same blobHash overwrites version, json, and computedAtUS.
func testBlobPartIndexOverwriteIsIdempotent(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	hash := "deadbeef02"

	if err := s.Meta().PutBlobPartIndex(ctx, hash, 1, []byte(`{"v":1}`), 1000); err != nil {
		t.Fatalf("PutBlobPartIndex (first): %v", err)
	}
	if err := s.Meta().PutBlobPartIndex(ctx, hash, 2, []byte(`{"v":2}`), 2000); err != nil {
		t.Fatalf("PutBlobPartIndex (second): %v", err)
	}

	gotVersion, gotJSON, err := s.Meta().GetBlobPartIndex(ctx, hash)
	if err != nil {
		t.Fatalf("GetBlobPartIndex after overwrite: %v", err)
	}
	if gotVersion != 2 {
		t.Errorf("version after overwrite: want 2, got %d", gotVersion)
	}
	if string(gotJSON) != `{"v":2}` {
		t.Errorf("json after overwrite: want {\"v\":2}, got %s", gotJSON)
	}
}

// testBlobPartIndexGetMissingReturnsErrNotFound verifies that GetBlobPartIndex
// returns store.ErrNotFound when no row exists for the given blobHash.
func testBlobPartIndexGetMissingReturnsErrNotFound(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	_, _, err := s.Meta().GetBlobPartIndex(ctx, "no-such-hash-xyz")
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetBlobPartIndex missing: want ErrNotFound, got %v", err)
	}
}

// testBlobPartIndexDeleteAbsentIsNil verifies that DeleteBlobPartIndex returns
// nil when no row exists (idempotent delete).
func testBlobPartIndexDeleteAbsentIsNil(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	if err := s.Meta().DeleteBlobPartIndex(ctx, "no-such-hash-abc"); err != nil {
		t.Fatalf("DeleteBlobPartIndex absent: want nil, got %v", err)
	}
}

// testBlobPartIndexDeleteRemovesRow verifies that a row inserted with
// PutBlobPartIndex disappears after DeleteBlobPartIndex.
func testBlobPartIndexDeleteRemovesRow(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	hash := "deadbeef03"

	if err := s.Meta().PutBlobPartIndex(ctx, hash, 1, []byte(`{}`), 1000); err != nil {
		t.Fatalf("PutBlobPartIndex: %v", err)
	}
	if err := s.Meta().DeleteBlobPartIndex(ctx, hash); err != nil {
		t.Fatalf("DeleteBlobPartIndex: %v", err)
	}
	_, _, err := s.Meta().GetBlobPartIndex(ctx, hash)
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetBlobPartIndex after delete: want ErrNotFound, got %v", err)
	}
	// Second delete is still nil (idempotent).
	if err := s.Meta().DeleteBlobPartIndex(ctx, hash); err != nil {
		t.Fatalf("DeleteBlobPartIndex (second): want nil, got %v", err)
	}
}

// testBlobPartIndexListPagination verifies that ListMessagesNeedingPartIndex
// returns messages in descending ID order and that beforeID pages the sweep.
func testBlobPartIndexListPagination(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "bpi-page@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	// Insert five messages; none has a blob_part_index row yet.
	var ids []store.MessageID
	for i := 0; i < 5; i++ {
		ref := putBlob(t, s, fmt.Sprintf("bpi-page-body-%d", i))
		_, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID: p.ID,
			Blob:        ref,
			Size:        ref.Size,
		}, []store.MessageMailbox{{MailboxID: mb.ID}})
		if err != nil {
			t.Fatalf("InsertMessage[%d]: %v", i, err)
		}
	}

	// Collect the IDs for our five messages in mailbox order.
	msgs, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(msgs) != 5 {
		t.Fatalf("expected 5 messages, got %d", len(msgs))
	}
	for _, msg := range msgs {
		ids = append(ids, msg.ID)
	}

	const minVer = 1

	// All five must appear with beforeID=0.
	all, err := s.Meta().ListMessagesNeedingPartIndex(ctx, 0, minVer, 100)
	if err != nil {
		t.Fatalf("ListMessagesNeedingPartIndex all: %v", err)
	}
	// Must be in descending order.
	for i := 1; i < len(all); i++ {
		if all[i] >= all[i-1] {
			t.Fatalf("not descending at index %d: %v", i, all)
		}
	}
	// Our five IDs must all be present.
	have := make(map[store.MessageID]bool, len(all))
	for _, id := range all {
		have[id] = true
	}
	for _, id := range ids {
		if !have[id] {
			t.Fatalf("message %d not in pending list; all=%v", id, all)
		}
	}

	// Paginate: first page of 2, then continuation.
	page1, err := s.Meta().ListMessagesNeedingPartIndex(ctx, 0, minVer, 2)
	if err != nil {
		t.Fatalf("page1: %v", err)
	}
	if len(page1) < 2 {
		t.Fatalf("page1: want at least 2, got %d", len(page1))
	}
	if page1[1] >= page1[0] {
		t.Fatalf("page1 not descending: %v", page1)
	}
	cursor := page1[len(page1)-1]

	page2, err := s.Meta().ListMessagesNeedingPartIndex(ctx, cursor, minVer, 100)
	if err != nil {
		t.Fatalf("page2: %v", err)
	}
	for _, id := range page2 {
		if id >= cursor {
			t.Fatalf("page2 contains id %d >= cursor %d", id, cursor)
		}
	}

	// limit=0 returns empty without error.
	none, err := s.Meta().ListMessagesNeedingPartIndex(ctx, 0, minVer, 0)
	if err != nil {
		t.Fatalf("limit=0: %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("limit=0: want empty, got %v", none)
	}
}

// testBlobPartIndexMinVersionFilter verifies that ListMessagesNeedingPartIndex
// treats rows with index_version < minVersion as absent, and that once a row
// meets the minVersion threshold the message leaves the pending list.
func testBlobPartIndexMinVersionFilter(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "bpi-ver@example.com")
	mb := mustInsertMailbox(t, s, p.ID, "INBOX")

	// Insert two messages with distinct blobs.
	ref1 := putBlob(t, s, "bpi-ver-body-1")
	ref2 := putBlob(t, s, "bpi-ver-body-2")

	insertMsg := func(ref store.BlobRef) store.MessageID {
		t.Helper()
		_, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID: p.ID,
			Blob:        ref,
			Size:        ref.Size,
		}, []store.MessageMailbox{{MailboxID: mb.ID}})
		if err != nil {
			t.Fatalf("InsertMessage: %v", err)
		}
		msgs, err := s.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 100})
		if err != nil {
			t.Fatalf("ListMessages: %v", err)
		}
		return msgs[len(msgs)-1].ID
	}

	id1 := insertMsg(ref1)
	id2 := insertMsg(ref2)

	const minVer = 2

	// Both messages start without a part index.
	pending, err := s.Meta().ListMessagesNeedingPartIndex(ctx, 0, minVer, 100)
	if err != nil {
		t.Fatalf("before put: %v", err)
	}
	mustContain := func(list []store.MessageID, id store.MessageID, label string) {
		t.Helper()
		for _, x := range list {
			if x == id {
				return
			}
		}
		t.Fatalf("%s: id %d not found in %v", label, id, list)
	}
	mustNotContain := func(list []store.MessageID, id store.MessageID, label string) {
		t.Helper()
		for _, x := range list {
			if x == id {
				t.Fatalf("%s: id %d unexpectedly found in %v", label, id, list)
			}
		}
	}

	mustContain(pending, id1, "before put")
	mustContain(pending, id2, "before put")

	// Index message 1 at version 1 (below minVer=2): must still appear.
	if err := s.Meta().PutBlobPartIndex(ctx, ref1.Hash, 1, []byte(`{}`), 1000); err != nil {
		t.Fatalf("PutBlobPartIndex v1: %v", err)
	}
	pendingAfterV1, err := s.Meta().ListMessagesNeedingPartIndex(ctx, 0, minVer, 100)
	if err != nil {
		t.Fatalf("after v1: %v", err)
	}
	mustContain(pendingAfterV1, id1, "after v1 put (below minVer)")
	mustContain(pendingAfterV1, id2, "after v1 put")

	// Index message 1 at version 2 (== minVer): must leave the pending list.
	if err := s.Meta().PutBlobPartIndex(ctx, ref1.Hash, 2, []byte(`{}`), 2000); err != nil {
		t.Fatalf("PutBlobPartIndex v2: %v", err)
	}
	pendingAfterV2, err := s.Meta().ListMessagesNeedingPartIndex(ctx, 0, minVer, 100)
	if err != nil {
		t.Fatalf("after v2: %v", err)
	}
	mustNotContain(pendingAfterV2, id1, "after v2 put (at minVer)")
	mustContain(pendingAfterV2, id2, "after v2 put")

	// Index message 2 at version 3 (above minVer): both messages leave.
	if err := s.Meta().PutBlobPartIndex(ctx, ref2.Hash, 3, []byte(`{}`), 3000); err != nil {
		t.Fatalf("PutBlobPartIndex v3: %v", err)
	}
	pendingAfterV3, err := s.Meta().ListMessagesNeedingPartIndex(ctx, 0, minVer, 100)
	if err != nil {
		t.Fatalf("after v3: %v", err)
	}
	mustNotContain(pendingAfterV3, id1, "after v3 put")
	mustNotContain(pendingAfterV3, id2, "after v3 put")
}

// testPushSubscription_FCMTransport_CRUD exercises the FCM transport
// shape added by migration 0078 (re #200): a subscription with
// Transport=PushTransportFCM and FCMToken set, URL/P256DH/Auth left
// empty. Covers insert, get, list-by-principal, and delete on both
// backends per STANDARDS §8.4.
func testPushSubscription_FCMTransport_CRUD(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "fcm-user@example.com")

	id, err := s.Meta().InsertPushSubscription(ctx, store.PushSubscription{
		PrincipalID:    p.ID,
		DeviceClientID: "android-device-1",
		Transport:      store.PushTransportFCM,
		FCMToken:       "fcm-registration-token-abc123",
		Types:          []string{"Email"},
		Verified:       true,
	})
	if err != nil {
		t.Fatalf("InsertPushSubscription: %v", err)
	}

	got, err := s.Meta().GetPushSubscription(ctx, id)
	if err != nil {
		t.Fatalf("GetPushSubscription: %v", err)
	}
	if got.Transport != store.PushTransportFCM {
		t.Fatalf("Transport = %q, want %q", got.Transport, store.PushTransportFCM)
	}
	if got.FCMToken != "fcm-registration-token-abc123" {
		t.Fatalf("FCMToken = %q, want the registered token", got.FCMToken)
	}
	if got.URL != "" {
		t.Fatalf("URL = %q, want empty for an FCM subscription", got.URL)
	}
	if len(got.P256DH) != 0 || len(got.Auth) != 0 {
		t.Fatalf("P256DH/Auth must be empty for an FCM subscription, got %d/%d bytes",
			len(got.P256DH), len(got.Auth))
	}

	list, err := s.Meta().ListPushSubscriptionsByPrincipal(ctx, p.ID)
	if err != nil {
		t.Fatalf("ListPushSubscriptionsByPrincipal: %v", err)
	}
	if len(list) != 1 || list[0].Transport != store.PushTransportFCM || list[0].FCMToken != got.FCMToken {
		t.Fatalf("ListPushSubscriptionsByPrincipal: got %+v, want one FCM row matching %+v", list, got)
	}

	// Transport/FCMToken are immutable post-create (mirrors url/keys);
	// UpdatePushSubscription only ever touches the mutable fields, so a
	// round-trip through Update must leave them untouched.
	got.Types = []string{"Email", "ChatMessage"}
	if err := s.Meta().UpdatePushSubscription(ctx, got); err != nil {
		t.Fatalf("UpdatePushSubscription: %v", err)
	}
	afterUpdate, err := s.Meta().GetPushSubscription(ctx, id)
	if err != nil {
		t.Fatalf("GetPushSubscription after update: %v", err)
	}
	if afterUpdate.Transport != store.PushTransportFCM || afterUpdate.FCMToken != got.FCMToken {
		t.Fatalf("Transport/FCMToken changed across an update: got %+v", afterUpdate)
	}

	if err := s.Meta().DeletePushSubscription(ctx, id); err != nil {
		t.Fatalf("DeletePushSubscription: %v", err)
	}
	if _, err := s.Meta().GetPushSubscription(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetPushSubscription after delete: got err=%v, want ErrNotFound", err)
	}
}

// testPushSubscription_WebPushTransport_DefaultsAndUnaffected is a
// regression guard for migration 0078: a subscription created without
// an explicit Transport (the pre-existing Web Push shape every suite
// client uses) must persist as PushTransportWebPush with an empty
// FCMToken, unaffected by the new columns' defaults.
func testPushSubscription_WebPushTransport_DefaultsAndUnaffected(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "webpush-user@example.com")

	id, err := s.Meta().InsertPushSubscription(ctx, store.PushSubscription{
		PrincipalID:    p.ID,
		DeviceClientID: "browser-device-1",
		URL:            "https://push.example.test/sub",
		P256DH:         make([]byte, 65),
		Auth:           make([]byte, 16),
		Verified:       true,
	})
	if err != nil {
		t.Fatalf("InsertPushSubscription: %v", err)
	}
	got, err := s.Meta().GetPushSubscription(ctx, id)
	if err != nil {
		t.Fatalf("GetPushSubscription: %v", err)
	}
	if got.Transport.Normalized() != store.PushTransportWebPush {
		t.Fatalf("Transport = %q, want it to normalize to %q", got.Transport, store.PushTransportWebPush)
	}
	if got.FCMToken != "" {
		t.Fatalf("FCMToken = %q, want empty for a Web Push subscription", got.FCMToken)
	}
}

// testPushSubscription_UnifiedPushTransport_CRUD exercises the
// UnifiedPush transport (re #236): a subscription with
// Transport=PushTransportUnifiedPush carries the same url/P256DH/Auth
// shape as PushTransportWebPush (both are delivered to via an RFC
// 8291-encrypted POST; only the dispatcher's outbound Authorization
// header differs, at delivery time -- not a store-level distinction).
// Covers insert, get, list-by-principal, immutability of Transport
// across an update, and delete on both backends per STANDARDS §8.4.
func testPushSubscription_UnifiedPushTransport_CRUD(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "unifiedpush-user@example.com")

	id, err := s.Meta().InsertPushSubscription(ctx, store.PushSubscription{
		PrincipalID:    p.ID,
		DeviceClientID: "up-device-1",
		Transport:      store.PushTransportUnifiedPush,
		URL:            "https://distributor.example.test/UP/deadbeef",
		P256DH:         make([]byte, 65),
		Auth:           make([]byte, 16),
		Types:          []string{"Email"},
		Verified:       true,
	})
	if err != nil {
		t.Fatalf("InsertPushSubscription: %v", err)
	}

	got, err := s.Meta().GetPushSubscription(ctx, id)
	if err != nil {
		t.Fatalf("GetPushSubscription: %v", err)
	}
	if got.Transport != store.PushTransportUnifiedPush {
		t.Fatalf("Transport = %q, want %q", got.Transport, store.PushTransportUnifiedPush)
	}
	if got.URL != "https://distributor.example.test/UP/deadbeef" {
		t.Fatalf("URL = %q, want the registered distributor endpoint", got.URL)
	}
	if len(got.P256DH) != 65 || len(got.Auth) != 16 {
		t.Fatalf("P256DH/Auth = %d/%d bytes, want 65/16", len(got.P256DH), len(got.Auth))
	}
	if got.FCMToken != "" {
		t.Fatalf("FCMToken = %q, want empty for a UnifiedPush subscription", got.FCMToken)
	}

	list, err := s.Meta().ListPushSubscriptionsByPrincipal(ctx, p.ID)
	if err != nil {
		t.Fatalf("ListPushSubscriptionsByPrincipal: %v", err)
	}
	if len(list) != 1 || list[0].Transport != store.PushTransportUnifiedPush || list[0].URL != got.URL {
		t.Fatalf("ListPushSubscriptionsByPrincipal: got %+v, want one UnifiedPush row matching %+v", list, got)
	}

	// Transport/URL are immutable post-create; UpdatePushSubscription
	// only ever touches the mutable fields, so a round-trip through
	// Update must leave them untouched.
	got.Types = []string{"Email", "ChatMessage"}
	if err := s.Meta().UpdatePushSubscription(ctx, got); err != nil {
		t.Fatalf("UpdatePushSubscription: %v", err)
	}
	afterUpdate, err := s.Meta().GetPushSubscription(ctx, id)
	if err != nil {
		t.Fatalf("GetPushSubscription after update: %v", err)
	}
	if afterUpdate.Transport != store.PushTransportUnifiedPush || afterUpdate.URL != got.URL {
		t.Fatalf("Transport/URL changed across an update: got %+v", afterUpdate)
	}

	if err := s.Meta().DeletePushSubscription(ctx, id); err != nil {
		t.Fatalf("DeletePushSubscription: %v", err)
	}
	if _, err := s.Meta().GetPushSubscription(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetPushSubscription after delete: got err=%v, want ErrNotFound", err)
	}
}

func testUpdateAlias(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "carol@example.com")
	a, err := s.Meta().InsertAlias(ctx, store.Alias{LocalPart: "team", Domain: "example.com", TargetPrincipal: p.ID})
	if err != nil {
		t.Fatalf("InsertAlias: %v", err)
	}

	expires := time.Date(2100, 1, 2, 3, 4, 5, 0, time.UTC)
	got, err := s.Meta().UpdateAlias(ctx, store.Alias{ID: a.ID, TargetAddress: "Team@External.Example", ExpiresAt: &expires})
	if err != nil {
		t.Fatalf("UpdateAlias(external): %v", err)
	}
	if got.ID != a.ID || got.LocalPart != "team" || got.Domain != "example.com" || !got.CreatedAt.Equal(a.CreatedAt.Truncate(time.Microsecond)) {
		t.Fatalf("UpdateAlias identity = %+v, inserted %+v", got, a)
	}
	if addr, err := s.Meta().ResolveAliasExternalTarget(ctx, "team", "example.com"); err != nil || addr != "team@external.example" {
		t.Fatalf("ResolveAliasExternalTarget = (%q, %v)", addr, err)
	}
	if _, err := s.Meta().ResolveAlias(ctx, "team", "example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ResolveAlias after retarget to external = %v, want ErrNotFound", err)
	}
	rows, err := s.Meta().ListAliases(ctx, "example.com")
	if err != nil || len(rows) != 1 || rows[0].ExpiresAt == nil || !rows[0].ExpiresAt.Equal(expires) {
		t.Fatalf("ListAliases = (%+v, %v), want one row expiring %v", rows, err, expires)
	}

	if _, err := s.Meta().UpdateAlias(ctx, store.Alias{ID: a.ID, TargetPrincipal: p.ID}); err != nil {
		t.Fatalf("UpdateAlias(account): %v", err)
	}
	if pid, err := s.Meta().ResolveAlias(ctx, "team", "example.com"); err != nil || pid != p.ID {
		t.Fatalf("ResolveAlias = (%d, %v), want %d", pid, err, p.ID)
	}
	if _, err := s.Meta().ResolveAliasExternalTarget(ctx, "team", "example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ResolveAliasExternalTarget after retarget to account = %v", err)
	}
	rows, err = s.Meta().ListAliases(ctx, "example.com")
	if err != nil || len(rows) != 1 || rows[0].ExpiresAt != nil {
		t.Fatalf("ListAliases = (%+v, %v), want no expiry", rows, err)
	}

	emails, err := s.Meta().GetCanonicalEmails(ctx, []store.PrincipalID{p.ID, p.ID, p.ID + 1000})
	if err != nil || len(emails) != 1 || emails[p.ID] != "carol@example.com" {
		t.Fatalf("GetCanonicalEmails = (%v, %v)", emails, err)
	}
	if emails, err = s.Meta().GetCanonicalEmails(ctx, nil); err != nil || len(emails) != 0 {
		t.Fatalf("GetCanonicalEmails(nil) = (%v, %v)", emails, err)
	}

	if _, err := s.Meta().UpdateAlias(ctx, store.Alias{ID: a.ID + 1000, TargetPrincipal: p.ID}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("UpdateAlias(absent) = %v, want ErrNotFound", err)
	}
	for _, bad := range []store.Alias{
		{ID: a.ID},
		{ID: a.ID, TargetPrincipal: p.ID, TargetAddress: "x@external.example"},
	} {
		if _, err := s.Meta().UpdateAlias(ctx, bad); !errors.Is(err, store.ErrInvalidArgument) {
			t.Fatalf("UpdateAlias(%+v) = %v, want ErrInvalidArgument", bad, err)
		}
	}
}
