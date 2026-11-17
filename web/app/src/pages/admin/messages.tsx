import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ExternalLink } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { Section } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { ChoiceButtons } from "@/components/choice-buttons";
import { FieldHelp } from "@/components/field-help";
import { Notice } from "@/components/notice";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import type { Messages } from "@/lib/types";
import { SaveBar } from "@/components/save-bar";
import { AnnouncementEmailsSection } from "@/pages/admin/announcement-emails";

const MAX = 500;
type Key = "pending" | "refused" | "suspended";
const WHO: Record<Key, { title: string; when: string; preview: string }> = {
  pending: { title: "Waiting for approval", when: "Shown to someone who signed in while new accounts need approval.", preview: "pending" },
  refused: { title: "Not invited", when: "Shown at sign-in to someone without an invitation while Garth is invite only.", preview: "refused" },
  suspended: { title: "Suspended (locked)", when: "Shown at sign-in to someone an administrator suspended.", preview: "suspended" },
};

/** What Garth says to people, in your words (Toft's Admin → Messages). */
export function AdminMessagesPage() {
  const q = useQuery({ queryKey: ["messages"], queryFn: api.messages });
  if (q.isLoading) return <Skeleton className="h-96 w-full max-w-3xl" />;
  if (q.error || !q.data) return <QueryError title="Messages could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} />;
  return (
    <div className="max-w-3xl">
      <PageHeader title="Messages" description="What people read in the banner, announcement emails, at the door, and when they’re let in." />
      <div className="space-y-6">
        <Announcement m={q.data} />
        <AnnouncementEmailsSection />
        {(Object.keys(WHO) as Key[]).map((k) => <DoorMessage key={k} k={k} text={q.data![k]} />)}
        <ApprovedMessage text={q.data.approved} />
      </div>
    </div>
  );
}

function DoorMessage({ k, text }: { k: Key; text: string }) {
  const qc = useQueryClient();
  const [d, setD] = useState(text);
  const save = useMutation({
    mutationFn: () => api.saveMessages({ [k]: d.trim() }),
    onSuccess: (x) => { qc.setQueryData(["messages"], x); toast.success("Saved"); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  const id = `msg-${k}`;
  return (
    <Section title={WHO[k].title} description={WHO[k].when} actions={<a href={`/login?denied=${WHO[k].preview}`} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 text-sm text-primary hover:underline">Preview <ExternalLink className="h-3.5 w-3.5" /></a>}>
      <div className="space-y-2 p-4">
        <Label htmlFor={id} className="sr-only">{WHO[k].title}</Label>
        <Textarea id={id} rows={3} value={d} maxLength={MAX} onChange={(e) => setD(e.target.value)} aria-describedby={`${id}-help`} />
        <FieldHelp id={`${id}-help`}>{d.length}/{MAX}. Plain text; say what happens next and who to ask.</FieldHelp>
      </div>
      <SaveBar dirty={d !== text} pending={save.isPending} invalid={!d.trim()} onSave={() => save.mutate()} onDiscard={() => setD(text)} />
    </Section>
  );
}

/** The email someone waiting for approval gets when an administrator lets them in. */
function ApprovedMessage({ text }: { text: string }) {
  const qc = useQueryClient();
  const [d, setD] = useState(text);
  const save = useMutation({
    mutationFn: () => api.saveMessages({ approved: d.trim() }),
    onSuccess: (x) => { qc.setQueryData(["messages"], x); toast.success("Saved"); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  return (
    <Section title="Approved" description="Emailed to someone when an administrator approves them, with a link to sign in.">
      <div className="space-y-2 p-4">
        <Label htmlFor="msg-approved" className="sr-only">Approved</Label>
        <Textarea id="msg-approved" rows={3} value={d} maxLength={MAX} onChange={(e) => setD(e.target.value)} aria-describedby="msg-approved-help" />
        <FieldHelp id="msg-approved-help">{d.length}/{MAX}. Sent only when email is set up and they have an address.</FieldHelp>
      </div>
      <SaveBar dirty={d !== text} pending={save.isPending} invalid={!d.trim()} onSave={() => save.mutate()} onDiscard={() => setD(text)} />
    </Section>
  );
}

function Announcement({ m }: { m: Messages }) {
  const qc = useQueryClient();
  const a = m.announcement ?? { text: "", tone: "info" as const, enabled: false };
  const [d, setD] = useState({ text: a.text, tone: a.tone, ends: a.ends_at ? a.ends_at.slice(0, 10) : "" });
  const dirty = d.text !== a.text || d.tone !== a.tone || d.ends !== (a.ends_at ? a.ends_at.slice(0, 10) : "");
  const save = useMutation({
    mutationFn: (enabled: boolean) => api.saveMessages({ announcement: { text: d.text.trim(), tone: d.tone, ends_at: d.ends ? new Date(d.ends + "T23:59:59Z").toISOString() : undefined, enabled } }),
    onSuccess: (x) => { qc.setQueryData(["messages"], x); toast.success(x.announcement?.enabled ? "Everyone sees the announcement" : "The announcement is hidden"); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  return (
    <Section title="Announcement" description="A banner across the top of every page, for everyone signed in." actions={<Switch checked={a.enabled} onCheckedChange={(v) => save.mutate(v)} disabled={!a.text && !d.text} aria-label="Show the announcement" />}>
      <div className="space-y-4 p-4">
        {d.text && <Notice tone={d.tone} title="Preview">{d.text}</Notice>}
        <div className="space-y-1.5">
          <Label htmlFor="ann-text">Text</Label>
          <Textarea id="ann-text" rows={2} value={d.text} maxLength={300} onChange={(e) => setD({ ...d, text: e.target.value })} />
        </div>
        <div className="flex flex-wrap items-end gap-4">
          <ChoiceButtons label="Tone" value={d.tone} onChange={(v) => setD({ ...d, tone: v as typeof d.tone })} options={[
            { value: "info", label: "Information", hint: "News, nothing to do." },
            { value: "attention", label: "Heads-up", hint: "Something people should plan for." },
            { value: "danger", label: "Problem", hint: "Something is broken now." },
          ]} />
          <div className="space-y-1.5">
            <Label htmlFor="ann-ends">Hide after</Label>
            <Input id="ann-ends" type="date" value={d.ends} onChange={(e) => setD({ ...d, ends: e.target.value })} className="w-44" />
          </div>
        </div>
        <SaveBar placement="page" dirty={dirty} pending={save.isPending} invalid={!d.text.trim()} onSave={() => save.mutate(a.enabled)}
          onDiscard={() => setD({ text: a.text, tone: a.tone, ends: a.ends_at ? a.ends_at.slice(0, 10) : "" })} />
      </div>
    </Section>
  );
}
