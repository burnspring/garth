import type { AlertAudience, AlertChannel, AlertMetric, AlertRule, AlertScope } from "@/lib/types";
import { money } from "@/lib/format";

// How a rule is said. One sentence per rule, built from its parts, so the
// table, the dialog's preview and a notification can never disagree.

export const METRIC: Record<AlertMetric, { label: string; noun: string; unit: string }> = {
  month: { label: "Spend this month", noun: "spending this month", unit: "" },
  day: { label: "Spend today", noun: "spending today", unit: "" },
  rate: { label: "Spending rate", noun: "spending rate", unit: "/h" },
  session: { label: "One session’s cost", noun: "cost of a single session", unit: "" },
};

export const SCOPE: Record<AlertScope, string> = {
  org: "The organization",
  each_user: "Each person",
  user: "One person",
  project: "One project",
  self: "You",
};

export const CHANNEL: Record<AlertChannel, string> = { in_app: "In Garth", email: "Email", slack: "Slack" };
export const AUDIENCE: Record<AlertAudience, string> = { admins: "Administrators", person: "The person", both: "The person and administrators" };

/** Rates are dollars per hour and a session has no budget, so neither takes a percentage. */
export function allowsPercent(scope: AlertScope, metric: AlertMetric): boolean {
  return (metric === "month" || metric === "day") && scope !== "project";
}

export function whose(r: Pick<AlertRule, "scope" | "subject" | "subject_label">): string {
  switch (r.scope) {
    case "org": return "the organization’s";
    case "each_user": return "anyone’s";
    case "self": return "your";
    case "user": return `${r.subject_label || r.subject || "this person"}’s`;
    case "project": return `“${r.subject_label || r.subject || "this project"}”’s`;
  }
}

export function lineText(r: Pick<AlertRule, "threshold" | "unit" | "metric" | "scope">): string {
  const which = r.metric === "day" ? "daily " : "monthly ";
  if (r.unit === "budget_pct") return `${r.threshold}% of ${r.scope === "org" ? `the organization’s ${which}budget` : r.scope === "self" ? `your ${which}budget` : `their ${which}budget`}`;
  return money(r.threshold) + METRIC[r.metric].unit;
}

/** "When anyone’s spending this month passes 80% of their budget" */
export function ruleSentence(r: Pick<AlertRule, "scope" | "subject" | "subject_label" | "metric" | "threshold" | "unit">): string {
  const s = `When ${whose(r)} ${METRIC[r.metric].noun} passes ${lineText(r)}`;
  return s.charAt(0).toUpperCase() + s.slice(1);
}

/** "tell administrators in Garth and by email" */
export function deliverySentence(r: Pick<AlertRule, "audience" | "channels" | "scope" | "slack_channel">): string {
  const who = r.scope === "self" ? "you" : r.audience === "admins" ? "administrators" : r.audience === "person" ? (r.scope === "org" || r.scope === "project" ? "administrators" : "the person") : "the person and administrators";
  const how = r.channels.map((c) => (c === "in_app" ? "in Garth" : c === "email" ? "by email" : `in Slack${r.slack_channel ? " " + r.slack_channel : ""}`));
  const list = how.length <= 1 ? how.join("") : how.slice(0, -1).join(", ") + " and " + how[how.length - 1];
  return `tell ${who}${list ? " " + list : ""}`;
}
