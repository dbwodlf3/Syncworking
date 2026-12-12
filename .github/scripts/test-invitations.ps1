$ErrorActionPreference = 'Stop'

$tests = @(
    'TestInvitationServerCertificates'
    'TestSecretTransfer'
    'TestSecretStorage'
    'TestSecretMCP'
    'TestSecretAPIRejectsRawValues'
    'TestDirectInviteDeliversOnlyToDiscoveredIdentity'
    'TestDirectOfferFitsReleasedInboxDeadline'
    'TestDirectInviteChecksCurrentProjectMembership'
    'TestDirectAdmissionRequiresGuestApprovalCode'
    'TestCancelDirectInvitationPreservesPendingAdmission'
    'TestJoinRechecksParsedCodeExpiry'
    'TestProjectAdmissionAndRevocation'
    'TestNearbySignedPresenceAndHistory'
    'TestNearbyLegacyInviteIsVisibleButCannotInvite'
    'TestNearbyInvitationProtocolsExpireIndependently'
    'TestLegacyNearbyMembershipUsesOnlyAnUnambiguousLiveAddress'
)

$pattern = '^(' + ($tests -join '|') + ')$'
$skippedTests = @()
$passed = @(go test -mod=readonly -count=1 -json -run $pattern ./internal/desktop | ForEach-Object {
    $testEvent = $_ | ConvertFrom-Json
    if ($testEvent.Output) { Write-Host -NoNewline $testEvent.Output }
    if ($testEvent.Action -eq 'skip') { $skippedTests += $testEvent.Test }
    if ($testEvent.Action -eq 'pass') { $testEvent.Test }
})
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
if ($skippedTests) { throw ('Skipped invitation tests: ' + ($skippedTests -join ', ')) }

foreach ($test in $tests) {
    if ($test -cnotin $passed) { throw "Missing test result for $test" }
}
