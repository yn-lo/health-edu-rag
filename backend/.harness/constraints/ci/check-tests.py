"""Check go test -json results. A package can pass even if individual tests skip."""
import json
import re
import sys
from collections import deque

required = {
    "checks": {
        "TestArch_FullScan", "TestRouteIntegrity_AllEndpointsReachable",
        "TestAuthGate_ProtectedEndpoints_RequireToken", "TestRoleGate_PatientCannotAccessStaffEndpoints",
        "TestUnverifiedTextNeverLeavesService", "TestPatientHistoryChecksAllSourcesWithoutChangingStoredMessages",
        "TestRevisionDuringGenerationRejectsDraft", "TestRuleRiskSurvivesAssessorOutage",
        "TestAnonymousContinuationRequiresOriginalDepartment", "TestGenerationAndReviewSharePopulationAndSeventhSource",
        "TestFilterAndToolsCannotEndAnAnswer", "TestStream_ConcurrentSameRequestID_OnlyOneWins",
        "TestPatientHistoryVisibilityAtAPI", "TestFinalSourceLookupFailsClosed",
        "TestWrongSafetyRouting", "TestClinicalCorpusIsValid", "TestScoreOutOfDomainRequiresFlag",
        "TestArticleService_Reject_ConcurrentEdit", "TestArticleService_Reject_RequiresReviewedVersion",
        "TestListAccounts_FilterScope",
    },
    "integration": {
        "TestCrisisOutboxAndEscalation", "TestArticleCreateWithMetadata", "TestUserDepartmentsTable",
        "TestSchemaMatchesEntities", "TestWithTx_CommitOnSuccess",
        "TestAccountSearchScope", "TestRetrievalVisibility", "TestMessagePersistenceAndOrder", "TestVectorizeAtomicSwap",
    },
    "local-api": {
        "TestAuth/EP04_Register", "TestAuth/EP05_Refresh", "TestWikiPublic/EP09_Detail",
        "TestWikiReferences/EP18_Apply", "TestWikiReferences/EP20_SourceDeptApprove",
        "TestWikiReferences/EP20_ApproveAlreadyApproved_409", "TestConfigSensitiveWords/EP36_Duplicate_409",
        "TestConfigRAG/EP44_DepartmentReadOnly", "TestChatStaffCrisis", "TestE2EChatCrisis/EP30_HandleHappy",
        "TestHealthz", "TestE2EChatSSE/EP23_VerifiedAnswer", "TestE2EChatSSE/Unsupported",
        "TestE2EChatSSE/ReviewError", "TestE2EChatSSE/Interrupted",
        "TestE2EChatSSE/EP23_CrisisTrigger", "TestE2EChatSSE/EP23_EmergencyTrigger",
    },
    "clinical": {"TestClinicalEvaluation"},
}[sys.argv[1]]
passed, skipped, failed = set(), {}, []
logs = {}
for line in sys.stdin:
    event = json.loads(line)
    action, name = event["Action"], event.get("Test")
    pkg = event.get("Package") or event.get("ImportPath")
    if action == "build-output":
        print(event["Output"], end="")
    elif action == "output":
        output = event["Output"]
        logs.setdefault(pkg, deque(maxlen=40)).append(output)
        if pkg.endswith("/service") and not name:
            coverage = re.search(r"coverage: ([0-9.]+)%", output)
            if coverage and float(coverage[1]) < 60:
                print(f"⚠ {pkg} 覆盖率 {coverage[1]}% 低于 60%")
    elif action == "pass" and name:
        passed.add(name)
    elif action == "skip" and name:  # 无测试文件的包也会发送包级 skip
        skipped[name] = f"{pkg}.{name}"
    elif action in ("fail", "build-fail"):
        failed.append(f"{pkg}.{name}" if name else pkg)
        if pkg in logs:
            print("".join(logs.pop(pkg)))

missing = required - passed - skipped.keys()
for label, items in [("FAIL", failed), ("SKIP", skipped.values()), ("未通过必测项", sorted(missing))]:
    if items:
        print(label, *items, sep="\n  ")
if failed or missing:
    sys.exit(1)
if skipped:
    sys.exit(3)
print(f"{sys.argv[1]} 必测项全部通过，共 {len(required)} 项")
