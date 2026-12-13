import { useState, type ReactNode } from "react";

import { ConfirmPhrase } from "@/components/confirm-phrase";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";

/** An irreversible delete: the name is typed to confirm it. */
export function DeleteConfirmDialog({ open, onClose, title, description, phrase, action, pending, onConfirm }: {
  open: boolean;
  onClose: () => void;
  title: string;
  description: ReactNode;
  phrase: string;
  action: string;
  pending: boolean;
  onConfirm: () => void;
}) {
  const [typed, setTyped] = useState("");
  return (
    <Dialog open={open} onOpenChange={(o) => { if (!o && !pending) { setTyped(""); onClose(); } }}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <div className="space-y-1.5">
          <p className="text-sm">Type <ConfirmPhrase text={phrase} /> to confirm.</p>
          <Input aria-label="Name to confirm" value={typed} onChange={(e) => setTyped(e.target.value)} autoFocus />
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => { setTyped(""); onClose(); }} disabled={pending}>Cancel</Button>
          <Button variant="destructive" disabled={typed !== phrase || pending} onClick={onConfirm}>{pending ? "Deleting…" : action}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
