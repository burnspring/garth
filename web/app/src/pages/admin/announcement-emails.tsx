import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Copy, Loader2, Mail, Plus, RotateCw, Send, TestTube2, Trash2 } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { Section } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { FieldRow } from "@/components/field-row";
import { FieldHelp } from "@/components/field-help";
import { Notice } from "@/components/notice";
import { ChoiceButtons } from "@/components/choice-buttons";
import { EmptyState } from "@/components/empty-state";
import { RelativeTime } from "@/components/relative-time";
import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import { buttonVariants } from "@/components/ui/button-variants";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { api, type AnnouncementDraft } from "@/lib/api";
import type { AnnouncementAudience, AnnouncementEmail, AnnouncementRecipient } from "@/lib/types";

const BASE = "/admin/messages/announcements";
const AUDIENCE: Record<AnnouncementAudience, string> = { all: "Everyone", admins: "Administrators" };
const REASON: Record<string, string> = {
  suspended: "Suspended",
  no_address: "No email address",
  gone: "Account removed",
  interrupted: "Garth restarted during the send",
};

/** Toft’s announcement emails, on Admin → Messages: what was sent, and drafts. */
export function AnnouncementEmailsSection() {
  const q = useQuery({ queryKey: ["announcement-emails"], queryFn: api.announcementEmails });
  return (
    <Section
      id="announcement-emails"
      title="Announcement emails"
      description="An email to everyone with an account, or to the administrators: news, maintenance, a change to know about."
      actions={<Link to={`${BASE}/new`} className={buttonVariants({ size: "sm", variant: "outline" })}><Plus className="h-4 w-4" /> New announcement</Link>}
    >
      {q.isLoading ? (
        <div className="p-4"><Skeleton className="h-24 w-full" /></div>
      ) : q.error || !q.data ? (
        <div className="p-4"><QueryError title="Announcement emails could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} /></div>
      ) : (
        <>
          {!q.data.can_send && (
            <div className="p-4 pb-0">
              <Notice tone="attention" title="Email isn’t set up">Drafts can be written; sending needs email on <Link to="/admin/notifications" className="font-medium text-primary hover:underline">Email and Slack</Link>.</Notice>
            </div>
          )}
          {q.data.announcements.length === 0 ? (
            <EmptyState icon={<Mail className="h-5 w-5" />} title="No announcements yet" description="Write one; you can send yourself a test before anyone gets it." />
          ) : (
            <div className="@container">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Subject</TableHead>
                    <TableHead className="hidden @xl:table-cell">To</TableHead>
                    <TableHead>Status</TableHead>
                    <TableHead className="hidden @2xl:table-cell">Delivered</TableHead>
                    <TableHead className="hidden @lg:table-cell">When</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {q.data.announcements.map((a) => (
                    <TableRow key={a.id}>
                      <TableCell className="max-w-0 w-full">
                        <Link to={`${BASE}/${a.id}`} className="block truncate font-medium text-primary hover:underline">{a.subject || "Untitled draft"}</Link>
                        {a.resend_of && <span className="text-xs text-muted-foreground">Sent again to those it failed for</span>}
                      </TableCell>
                      <TableCell className="hidden whitespace-nowrap @xl:table-cell">{AUDIENCE[a.audience]}</TableCell>
                      <TableCell><StatusBadge status={a.status} /></TableCell>
                      <TableCell className="hidden whitespace-nowrap tabular-nums @2xl:table-cell">{a.status === "draft" ? "—" : `${a.delivered} of ${a.resolved}`}{a.failed + a.abandoned > 0 && <span className="text-destructive"> · {a.failed + a.abandoned} not</span>}</TableCell>
                      <TableCell className="hidden whitespace-nowrap @lg:table-cell"><RelativeTime iso={a.sent_at ?? a.updated_at} /></TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </>
      )}
    </Section>
  );
}

/** One announcement: a compose box while it is a draft, a record once it is sent. */
export function AnnouncementEmailPage() {
  const { id = "new" } = useParams();
  const isNew = id === "new";
  const q = useQuery({
    queryKey: ["announcement-email", id],
    queryFn: () => api.announcementEmail(id),
    enabled: !isNew,
    refetchInterval: (q) => (q.state.data?.announcement.status === "sending" ? 2000 : false),
  });
  const list = useQuery({ queryKey: ["announcement-emails"], queryFn: api.announcementEmails, enabled: isNew });
  if (isNew) {
    if (list.isLoading) return <Skeleton className="h-96 w-full max-w-3xl" />;
    const blank: AnnouncementEmail = { id: "", subject: "", body: "", link_url: "", link_text: "", audience: "all", status: "draft", created_by: "", created_at: "", updated_at: "", resolved: 0, delivered: 0, failed: 0, skipped: 0, abandoned: 0, pending: 0 };
    return <Compose a={blank} canSend={!!list.data?.can_send} />;
  }
  if (q.isLoading) return <Skeleton className="h-96 w-full max-w-3xl" />;
  if (q.error || !q.data) return <QueryError title="The announcement could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} />;
  const { announcement: a } = q.data;
  return a.status === "draft"
    ? <Compose key={a.id} a={a} canSend={q.data.can_send} />
    : <Record a={a} recipients={q.data.recipients} resendable={q.data.resendable} canSend={q.data.can_send} />;
}

function Back() {
  return <Link to="/admin/messages#announcement-emails" className="text-sm text-primary hover:underline">← Messages</Link>;
}

function Compose({ a, canSend }: { a: AnnouncementEmail; canSend: boolean }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const init: AnnouncementDraft = { subject: a.subject, body: a.body, link_url: a.link_url, link_text: a.link_text, audience: a.audience };
  const [d, setD] = useState<AnnouncementDraft>(init);
  const [rowId, setRowId] = useState(a.id);
  const [saved, setSaved] = useState(init);
  const [confirm, setConfirm] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const dirty = JSON.stringify(d) !== JSON.stringify(saved);
  const linkBad = d.link_url.trim() !== "" && !/^https:\/\/[^\s/]+/.test(d.link_url.trim());
  const ready = !!d.subject.trim() && !!d.body.trim() && !linkBad;
  const est = useQuery({ queryKey: ["announcement-estimate", d.audience], queryFn: () => api.estimateAnnouncementAudience(d.audience) });
  const isResend = !!a.resend_of;

  /** Saved first: a test or a send is of what is on the screen. A new draft is made on its first save. */
  const persist = async (): Promise<string> => {
    if (rowId && !dirty) return rowId;
    if (!rowId) {
      const made = await api.createAnnouncementEmail(d);
      setRowId(made.id);
      setSaved(d);
      navigate(`${BASE}/${made.id}`, { replace: true });
      return made.id;
    }
    await api.saveAnnouncementEmail(rowId, d);
    setSaved(d);
    return rowId;
  };
  const save = useMutation({
    mutationFn: persist,
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["announcement-emails"] }); toast.success("Draft saved"); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  const test = useMutation({
    mutationFn: async () => api.testAnnouncementEmail(await persist()),
    onSuccess: (x) => toast.success(`Test sent to ${x.sent_to}`),
    onError: (e) => toast.error(`Couldn’t send the test: ${(e as Error).message}`),
  });
  const send = useMutation({
    mutationFn: async () => api.sendAnnouncementEmail(await persist()),
    onSuccess: (x) => {
      setConfirm(false);
      qc.invalidateQueries({ queryKey: ["announcement-emails"] });
      qc.setQueryData(["announcement-email", x.announcement.id], undefined);
      qc.invalidateQueries({ queryKey: ["announcement-email", x.announcement.id] });
      toast.success(`Sending to ${x.announcement.pending} ${x.announcement.pending === 1 ? "person" : "people"}`);
    },
    onError: (e) => toast.error(`Couldn’t send: ${(e as Error).message}`),
  });
  const remove = useMutation({
    mutationFn: () => api.deleteAnnouncementEmail(rowId),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["announcement-emails"] }); toast.success("Draft deleted"); navigate("/admin/messages#announcement-emails"); },
    onError: (e) => toast.error(`Couldn’t delete: ${(e as Error).message}`),
  });
  const busy = save.isPending || test.isPending || send.isPending;
  const e = est.data;

  return (
    <div className="max-w-3xl">
      <Back />
      <PageHeader title={rowId ? (saved.subject || "Untitled draft") : "New announcement"} description="An email from Garth. Plain text; it ends with who sent it and why the person is getting it." />
      <div className="space-y-6">
        <Section title="Message">
          <div className="divide-y divide-border/60 px-4 [&>*]:py-3.5">
            <FieldRow htmlFor="ann-subject" label="Subject" help="One line, at most 200 characters.">
              <Input id="ann-subject" value={d.subject} maxLength={200} onChange={(ev) => setD({ ...d, subject: ev.target.value })} />
            </FieldRow>
            <div className="space-y-1.5">
              <Label htmlFor="ann-body">Message</Label>
              <Textarea id="ann-body" rows={10} value={d.body} maxLength={10000} onChange={(ev) => setD({ ...d, body: ev.target.value })} aria-describedby="ann-body-help" />
              <FieldHelp id="ann-body-help">{d.body.length.toLocaleString()}/10,000. Plain text; blank lines make paragraphs.</FieldHelp>
            </div>
            <FieldRow htmlFor="ann-link" label="Link" help={linkBad ? <span className="text-destructive">An https:// address.</span> : "Optional: where to read more. Printed under the message."}>
              <Input id="ann-link" value={d.link_url} placeholder="https://" onChange={(ev) => setD({ ...d, link_url: ev.target.value })} className="font-mono md:text-xs" aria-invalid={linkBad} />
            </FieldRow>
            <FieldRow htmlFor="ann-link-text" label="Link text" help="Optional: what the link is, as in “Status page”.">
              <Input id="ann-link-text" value={d.link_text} maxLength={80} disabled={!d.link_url.trim()} onChange={(ev) => setD({ ...d, link_text: ev.target.value })} />
            </FieldRow>
          </div>
        </Section>

        <Section title="Who gets it" description={isResend ? "A resend goes to those the first send failed for." : "Counted now; the list is fixed at the moment you send."}>
          <div className="space-y-3 p-4">
            {!isResend && (
              <ChoiceButtons label="Audience" value={d.audience} onChange={(v) => setD({ ...d, audience: v as AnnouncementAudience })} options={[
                { value: "all", label: "Everyone", hint: "Everyone with an account here." },
                { value: "admins", label: "Administrators", hint: "Only the administrators." },
              ]} />
            )}
            {e && (
              <p className="text-sm">
                <span className="font-medium tabular-nums">{e.deliverable}</span> {e.deliverable === 1 ? "person" : "people"} will get it.
                {e.skipped_no_address + e.skipped_suspended > 0 && (
                  <span className="text-muted-foreground"> Skipped: {[e.skipped_no_address && `${e.skipped_no_address} with no email address`, e.skipped_suspended && `${e.skipped_suspended} suspended`].filter(Boolean).join(", ")}.</span>
                )}
              </p>
            )}
          </div>
        </Section>

        {!canSend && <Notice tone="attention" title="Email isn’t set up">You can save this draft. To test or send it, set up email on <Link to="/admin/notifications" className="font-medium text-primary hover:underline">Email and Slack</Link>.</Notice>}

        <div className="flex flex-wrap items-center gap-2">
          <Button onClick={() => setConfirm(true)} disabled={busy || !ready || !canSend || (e?.deliverable ?? 0) === 0}><Send className="h-4 w-4" /> Send…</Button>
          <Button variant="outline" onClick={() => test.mutate()} disabled={busy || !ready || !canSend}>
            {test.isPending ? <Loader2 className="h-4 w-4 animate-spin" /> : <TestTube2 className="h-4 w-4" />}{test.isPending ? "Sending test…" : "Send me a test"}
          </Button>
          <Button variant="outline" onClick={() => save.mutate()} disabled={busy || !dirty || linkBad}>{save.isPending ? "Saving…" : "Save draft"}</Button>
          {rowId && <Button variant="ghost" className="ml-auto text-destructive" onClick={() => setDeleting(true)} disabled={busy}><Trash2 className="h-4 w-4" /> Delete draft…</Button>}
        </div>
        {ready && canSend && (e?.deliverable ?? 0) === 0 && <p className="text-xs text-muted-foreground">Nobody in this audience has an email address to send to.</p>}
      </div>

      <Dialog open={confirm} onOpenChange={(o) => !o && !send.isPending && setConfirm(false)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Send “{d.subject.trim()}”?</DialogTitle>
            <DialogDescription>
              It goes to {e?.deliverable ?? 0} {e?.deliverable === 1 ? "person" : "people"} ({AUDIENCE[d.audience].toLowerCase()}) and can’t be taken back. The record of who got it stays on this page.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setConfirm(false)} disabled={send.isPending}>Cancel</Button>
            <Button onClick={() => send.mutate()} disabled={send.isPending}>{send.isPending ? "Sending…" : "Send"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <Dialog open={deleting} onOpenChange={(o) => !o && !remove.isPending && setDeleting(false)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Delete this draft?</DialogTitle>
            <DialogDescription>Nobody has been sent it; the draft is gone for good.</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setDeleting(false)} disabled={remove.isPending}>Cancel</Button>
            <Button variant="destructive" onClick={() => remove.mutate()} disabled={remove.isPending}>{remove.isPending ? "Deleting…" : "Delete draft"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

function Record({ a, recipients, resendable, canSend }: { a: AnnouncementEmail; recipients: AnnouncementRecipient[]; resendable: number; canSend: boolean }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const resend = useMutation({
    mutationFn: () => api.resendAnnouncementEmail(a.id),
    onSuccess: (x) => { qc.invalidateQueries({ queryKey: ["announcement-emails"] }); toast.success(`Sending again to ${x.announcement.pending} ${x.announcement.pending === 1 ? "person" : "people"}`); navigate(`${BASE}/${x.announcement.id}`); },
    onError: (e) => toast.error(`Couldn’t send again: ${(e as Error).message}`),
  });
  const dup = useMutation({
    mutationFn: () => api.duplicateAnnouncementEmail(a.id),
    onSuccess: (x) => { qc.invalidateQueries({ queryKey: ["announcement-emails"] }); toast.success("Copied to a new draft"); navigate(`${BASE}/${x.id}`); },
    onError: (e) => toast.error(`Couldn’t copy: ${(e as Error).message}`),
  });
  const done = a.resolved - a.pending;
  return (
    <div className="max-w-3xl">
      <Back />
      <PageHeader title={a.subject} description={<>To {AUDIENCE[a.audience].toLowerCase()}{a.resend_of && <>, again to those the <Link to={`${BASE}/${a.resend_of}`} className="text-primary hover:underline">first send</Link> failed for</>}. Sent by {a.sent_by}{a.sent_at && <> <RelativeTime iso={a.sent_at} /></>}.</>} />
      <div className="space-y-6">
        <Section title="Delivery" actions={<StatusBadge status={a.status} />}>
          <div className="space-y-3 p-4">
            {a.status === "sending" && <p className="text-sm">Sent to {done} of {a.resolved} so far…</p>}
            <p className="text-sm tabular-nums">
              {a.delivered} delivered{a.failed > 0 && <>, <span className="text-destructive">{a.failed} failed</span></>}{a.abandoned > 0 && <>, {a.abandoned} interrupted</>}{a.skipped > 0 && <>, {a.skipped} skipped</>}.
            </p>
            <div className="flex flex-wrap gap-2">
              {a.status === "sent" && resendable > 0 && (
                <Button onClick={() => resend.mutate()} disabled={resend.isPending || !canSend}><RotateCw className="h-4 w-4" />{resend.isPending ? "Sending…" : `Send again to ${resendable}`}</Button>
              )}
              <Button variant="outline" onClick={() => dup.mutate()} disabled={dup.isPending}><Copy className="h-4 w-4" /> Copy to a new draft</Button>
            </div>
          </div>
        </Section>
        <Section title="Message">
          <div className="space-y-2 p-4">
            <p className="whitespace-pre-wrap text-sm">{a.body}</p>
            {a.link_url && <p className="text-sm">{a.link_text && `${a.link_text}: `}<a href={a.link_url} target="_blank" rel="noopener noreferrer" className="font-mono text-xs text-primary hover:underline">{a.link_url}</a></p>}
          </div>
        </Section>
        <Section title="Recipients" description="One row per person in the audience when it was sent, and what happened.">
          <div className="@container">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Person</TableHead>
                  <TableHead>Status</TableHead>
                  <TableHead className="hidden @xl:table-cell">Why</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {recipients.map((r) => (
                  <TableRow key={r.id}>
                    <TableCell className="max-w-0 w-full">
                      <span className="block truncate">{r.username}</span>
                      {r.email && <span className="block truncate font-mono text-xs text-muted-foreground">{r.email}</span>}
                    </TableCell>
                    <TableCell><StatusBadge status={r.status} /></TableCell>
                    <TableCell className="hidden max-w-64 truncate text-xs text-muted-foreground @xl:table-cell">{r.reason ? (REASON[r.reason] ?? r.reason) : r.attempts > 1 ? `After ${r.attempts} tries` : ""}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        </Section>
      </div>
    </div>
  );
}
