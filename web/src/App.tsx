import { Navigate, Route, Routes } from 'react-router'
import { AppShell } from './shell/AppShell'
import { ItemsPage } from './features/admin/ItemsPage'
import { MembersPage } from './features/admin/MembersPage'
import { OrgPage } from './features/admin/OrgPage'
import { EntryPage } from './features/entry/EntryPage'
import { ExecSummariesPage } from './features/rca/ExecSummariesPage'
import { HomeRedirect } from './pages/HomeRedirect'
import { NotFoundPage } from './pages/NotFoundPage'
import { RequireAdmin } from './pages/RequireAdmin'
import { OverviewPage } from './features/scorecard/OverviewPage'
import { ReportPage } from './features/scorecard/ReportPage'
import { TablePageRoute } from './features/scorecard/TablePage'
import { ScorecardFrame } from './features/scorecard/ScorecardFrame'
import { ScorecardRedirect } from './features/scorecard/ScorecardPage'
import { ImportPage } from './features/admin/ImportPage'
import { MethodologyPage } from './features/admin/MethodologyPage'
import { RecordTypesPage } from './features/admin/RecordTypesPage'
import { TemplatesPage } from './features/admin/TemplatesPage'
import { SetupWizard } from './features/import/setup/SetupWizard'
import { AccessTokensPage } from './features/settings/AccessTokensPage'
import { AskSamSettingsPage } from './features/settings/AskSamSettingsPage'
import { AssistantAdminPage } from './features/admin/AssistantAdminPage'
import { NotificationsAdminPage } from './features/admin/NotificationsAdminPage'
import { ClosePage } from './features/admin/ClosePage'
import { CloseBoardPage } from './features/close/CloseBoardPage'
import { WorkListPage } from './features/work/WorkListPage'

export function App() {
  return (
    <Routes>
      <Route element={<AppShell />}>
        <Route index element={<HomeRedirect />} />
        <Route path="scorecards" element={<Navigate to="/" replace />} />
        <Route path="scorecards/:sc" element={<ScorecardFrame />}>
          <Route index element={<ScorecardRedirect />} />
          <Route path="overview" element={<OverviewPage />} />
          <Route path="table" element={<TablePageRoute />} />
          <Route path="report" element={<ReportPage />} />
          <Route path="exec-summaries" element={<ExecSummariesPage />} />
          <Route path="close" element={<CloseBoardPage />} />
          <Route path="tasks" element={<WorkListPage />} />
        </Route>
        <Route path="entry" element={<EntryPage />} />
        <Route path="settings">
          <Route index element={<Navigate to="tokens" replace />} />
          <Route path="tokens" element={<AccessTokensPage />} />
          <Route path="ask-sam" element={<AskSamSettingsPage />} />
        </Route>
        <Route path="admin" element={<RequireAdmin />}>
          <Route index element={<Navigate to="org" replace />} />
          <Route path="org" element={<OrgPage />} />
          <Route path="items" element={<ItemsPage />} />
          <Route path="members" element={<MembersPage />} />
          <Route path="close" element={<ClosePage />} />
          <Route path="methodology" element={<MethodologyPage />} />
          <Route path="import" element={<ImportPage />} />
          <Route path="import/setup" element={<SetupWizard />} />
          <Route path="record-types" element={<RecordTypesPage />} />
          <Route path="templates" element={<TemplatesPage />} />
          <Route path="notifications" element={<NotificationsAdminPage />} />
          <Route path="assistant" element={<AssistantAdminPage />} />
        </Route>
        <Route path="*" element={<NotFoundPage />} />
      </Route>
    </Routes>
  )
}
