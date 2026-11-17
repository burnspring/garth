import { Fragment } from "react";
import { OpenFromToftPage } from "@/pages/open-toft";
import { DocumentationPage } from "@/pages/documentation";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { BrowserRouter, Navigate, Route, Routes, useLocation } from "react-router-dom";
import { Toaster } from "sonner";
import { Loader2 } from "lucide-react";

import { Layout } from "@/components/layout/layout";
import { AdminLayout } from "@/components/layout/admin-layout";
import { ErrorBoundary } from "@/components/error-boundary";
import { useAuth } from "@/hooks/use-auth";
import { displayTimeZone } from "@/lib/time";
import { setOnExpired } from "@/lib/api";
import { LoginPage } from "@/pages/login";
import { ProjectsPage } from "@/pages/projects";
import { ProjectPage } from "@/pages/project/project";
import { SessionPage } from "@/pages/session/session";
import { UsagePage } from "@/pages/usage";
import { SessionsPage } from "@/pages/sessions";
import { MePage } from "@/pages/me";
import { NotFoundPage } from "@/pages/not-found";
import { AdminHomePage } from "@/pages/admin/home";
import { AdminSessionsPage } from "@/pages/admin/sessions";
import { AdminCostsPage } from "@/pages/admin/costs";
import { AdminModelsPage } from "@/pages/admin/models";
import { AdminSandboxPage } from "@/pages/admin/sandbox";
import { AdminPeoplePage } from "@/pages/admin/people";
import { AdminSettingsPage } from "@/pages/admin/settings";
import { AdminActivityPage } from "@/pages/admin/activity";
import { AdminSystemPage } from "@/pages/admin/system";
import { TranscriptPage } from "@/pages/session/transcript";
import { AdminAlertsPage } from "@/pages/admin/alerts";
import { AdminSourcesPage } from "@/pages/admin/sources";
import { AdminGroupsPage } from "@/pages/admin/groups";
import { AdminTagsPage } from "@/pages/admin/tags";
import { AdminProjectsPage } from "@/pages/admin/projects";
import { AdminPersonPage } from "@/pages/admin/person";
import { AdminSignInPage } from "@/pages/admin/sign-in";
import { AdminTemplatesPage } from "@/pages/admin/templates";
import { AdminGitHostsPage } from "@/pages/admin/git-hosts";
import { AdminToftInstallsPage } from "@/pages/admin/toft-installs";
import { AdminNotificationsPage } from "@/pages/admin/notifications";
import { AdminMessagesPage } from "@/pages/admin/messages";
import { AnnouncementEmailPage } from "@/pages/admin/announcement-emails";
import { AdminStoragePage } from "@/pages/admin/storage";
import { GroupsPage } from "@/pages/groups";
import { GroupPage } from "@/pages/group";

const queryClient = new QueryClient({
  defaultOptions: { queries: { retry: 1, refetchOnWindowFocus: false } },
});
setOnExpired(() => {
  if (queryClient.getQueryData(["me"])) {
    queryClient.setQueryData(["me"], null);
    const back = location.pathname + location.search;
    location.assign(`/login?expired=1&redirect=${encodeURIComponent(back)}`);
  }
});

function Protected({ children, admin = false }: { children: React.ReactNode; admin?: boolean }) {
  const { me, loading } = useAuth();
  const location = useLocation();
  if (loading) {
    return (
      <div className="flex min-h-screen items-center justify-center text-muted-foreground">
        <Loader2 className="h-5 w-5 animate-spin" aria-label="Loading" />
      </div>
    );
  }
  if (!me) return <Navigate to={`/login?redirect=${encodeURIComponent(location.pathname + location.search)}`} replace />;
  if (admin && !me.admin) return <Navigate to="/" replace />;
  // Keyed by the display zone, so a change of zone redraws every time on screen.
  return <Fragment key={displayTimeZone() ?? "browser"}>{children}</Fragment>;
}

export default function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <Routes>
          <Route path="/login" element={<ErrorBoundary><LoginPage /></ErrorBoundary>} />
          <Route element={<Protected><Layout /></Protected>}>
            <Route index element={<ProjectsPage />} />
            <Route path="projects/:id/:tab?" element={<ProjectPage />} />
            <Route path="sessions" element={<SessionsPage />} />
            <Route path="sessions/:id" element={<SessionPage />} />
            <Route path="sessions/:id/transcript" element={<TranscriptPage />} />
            <Route path="open/toft" element={<OpenFromToftPage />} />
            <Route path="usage" element={<UsagePage />} />
            <Route path="groups" element={<GroupsPage />} />
            <Route path="groups/:id" element={<GroupPage />} />
            <Route path="me/:tab?" element={<MePage />} />
            <Route path="docs" element={<DocumentationPage />} />
            <Route path="admin" element={<Protected admin><AdminLayout /></Protected>}>
              <Route index element={<AdminHomePage />} />
              <Route path="sessions" element={<AdminSessionsPage />} />
              <Route path="costs" element={<AdminCostsPage />} />
              <Route path="alerts" element={<AdminAlertsPage />} />
              <Route path="models" element={<AdminModelsPage />} />
              <Route path="sandbox" element={<AdminSandboxPage />} />
              <Route path="people" element={<AdminPeoplePage />} />
              <Route path="settings" element={<AdminSettingsPage />} />
              <Route path="policies" element={<Navigate to="/admin/settings" replace />} />
              <Route path="sources" element={<AdminSourcesPage />} />
              <Route path="groups" element={<AdminGroupsPage />} />
              <Route path="tags" element={<AdminTagsPage />} />
              <Route path="projects" element={<AdminProjectsPage />} />
              <Route path="people/:name" element={<AdminPersonPage />} />
              <Route path="sign-in" element={<AdminSignInPage />} />
              <Route path="templates" element={<AdminTemplatesPage />} />
              <Route path="git-hosts" element={<AdminGitHostsPage />} />
              <Route path="toft" element={<AdminToftInstallsPage />} />
              <Route path="notifications" element={<AdminNotificationsPage />} />
              <Route path="messages" element={<AdminMessagesPage />} />
              <Route path="messages/announcements/:id" element={<AnnouncementEmailPage />} />
              <Route path="storage" element={<AdminStoragePage />} />
              <Route path="activity" element={<AdminActivityPage />} />
              <Route path="system" element={<AdminSystemPage />} />
            </Route>
            <Route path="*" element={<NotFoundPage />} />
          </Route>
        </Routes>
      </BrowserRouter>
      <Toaster richColors position="bottom-right" />
    </QueryClientProvider>
  );
}
