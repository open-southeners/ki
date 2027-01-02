import { useQuery } from "@tanstack/react-query";
import { TriangleAlert } from "lucide-react";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { formatDateTime, formatRelative } from "@/lib/format";
import { useApi } from "@/lib/rpc-context";
import type { HostUpdates } from "@/lib/types";
import { ErrorState, Mono, StatusBadge } from "./common";
import { hostUpdatesBadge } from "./logic";

const REFRESH_MS = 5 * 60_000;

/** The server's OS with its pending updates, and a notice when it needs a reboot. */
export function HostUpdatesCard() {
  const api = useApi();
  const q = useQuery({ queryKey: ["host", "updates"], queryFn: () => api.host.updates(), refetchInterval: REFRESH_MS });

  if (q.isPending) return null;
  if (q.isError) {
    return (
      <Card>
        <CardContent className="p-4">
          <ErrorState title="System updates unavailable" error={q.error} onRetry={() => void q.refetch()} className="p-0" />
        </CardContent>
      </Card>
    );
  }
  const { supported, reason, os, reboot, packages, packages_error, automatic_security_updates: automatic } = q.data;
  if (!supported) return <p className="text-xs text-muted-foreground">System updates are not shown: {reason}.</p>;

  return (
    <section aria-label="System updates" className="grid gap-3">
      {reboot?.required && (
        <Alert variant="warning">
          <TriangleAlert aria-hidden />
          <div className="grid gap-1">
            <AlertTitle>A reboot is required to apply system updates</AlertTitle>
            <AlertDescription>
              {reboot.packages.length > 0 ? (
                <>
                  Waiting for it: <Mono className="break-words">{reboot.packages.join(", ")}</Mono>.{" "}
                </>
              ) : null}
              Rebooting makes your sites unavailable for a few minutes, so ki leaves it to you. Last flagged{" "}
              {formatDateTime(reboot.flagged_at)}.
            </AlertDescription>
          </div>
        </Alert>
      )}
      <Card>
        <CardContent className="flex flex-wrap items-center gap-x-4 gap-y-2 p-4 text-sm">
          <div className="min-w-0">
            <p className="font-medium">{os.name || "Linux"}</p>
            <Mono className="text-xs text-muted-foreground">{os.kernel}</Mono>
          </div>
          <StatusBadge spec={hostUpdatesBadge(packages)} />
          <p className="min-w-0 basis-full text-xs sm:flex-1 sm:basis-0 text-muted-foreground">
            {automatic ? (
              "Security updates install automatically."
            ) : (
              <>
                Security updates don&apos;t install automatically. Turn them on with{" "}
                <Mono className="text-xs">sudo ki agent host auto-updates on</Mono>.
              </>
            )}{" "}
            {packages_error ??
              (packages?.refreshed_at
                ? `Checked ${formatRelative(packages.refreshed_at)}.`
                : "The package lists were never downloaded.")}
          </p>
          {packages && packages.items.length > 0 && <PendingUpdates packages={packages} />}
        </CardContent>
      </Card>
    </section>
  );
}

function PendingUpdates({ packages }: { packages: NonNullable<HostUpdates["packages"]> }) {
  return (
    <Dialog>
      <DialogTrigger asChild>
        <Button size="sm" variant="outline">
          View updates
        </Button>
      </DialogTrigger>
      <DialogContent className="max-h-[85vh] max-w-2xl overflow-y-auto">
        <DialogHeader>
          <DialogTitle>Pending system updates</DialogTitle>
          <DialogDescription>
            {packages.total} pending, {packages.security} of them security updates.
            {packages.truncated && ` The first ${packages.items.length} are listed.`}
          </DialogDescription>
        </DialogHeader>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Package</TableHead>
              <TableHead>Installed</TableHead>
              <TableHead>Available</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {packages.items.map((p) => (
              <TableRow key={p.name}>
                <TableCell>
                  <span className="flex flex-wrap items-center gap-2">
                    <Mono>{p.name}</Mono>
                    {p.security && <StatusBadge spec={{ tone: "warning", label: "security" }} />}
                  </span>
                </TableCell>
                <TableCell>
                  <Mono className="break-all text-muted-foreground">{p.current}</Mono>
                </TableCell>
                <TableCell>
                  <Mono className="break-all">{p.candidate}</Mono>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </DialogContent>
    </Dialog>
  );
}
