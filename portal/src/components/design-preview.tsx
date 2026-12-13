import { Badge } from "@/components/ui/badge";
import type { DesignPreview as Preview } from "@/lib/packages";

// One colour per letter, so the eye sees four letters and not a grey block.
const LETTER: Record<string, string> = {
  A: "text-emerald-700",
  C: "text-sky-700",
  G: "text-amber-700",
  T: "text-rose-700",
};

/**
 * The first strands of the DNA design, or the proof that it is gone.
 *
 * After vaulting the platform answers 410 for the design: it deleted it,
 * with the encrypted file (rule 3). Showing "design purged" here, where the
 * letters were a moment ago, is the purge made visible.
 */
export function DesignPreview({ preview, purged }: { preview: Preview | undefined; purged: boolean }) {
  if (purged || preview?.state === "purged") {
    return (
      <div className="space-y-2 rounded-lg border border-dashed p-4" data-testid="design-purged">
        <Badge variant="outline" className="text-sm">
          Deleted from the platform
        </Badge>
        <p className="text-sm text-muted-foreground">
          The platform deleted the DNA sequence and the encrypted file. The only copy is now the DNA in the
          lab&apos;s vault.
        </p>
      </div>
    );
  }
  if (!preview || preview.state === "not_yet") {
    return <p className="text-sm text-muted-foreground">The DNA sequence appears here once the file is converted.</p>;
  }

  // FASTA: a line starting with ">" names a strand, the next line is its letters.
  const lines = preview.fasta.trim().split("\n");
  return (
    <pre
      role="region"
      aria-label="DNA sequence"
      tabIndex={0}
      className="rounded-lg border bg-background p-3 font-mono text-xs leading-5 whitespace-pre-wrap outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 roomy:max-h-72 roomy:overflow-auto"
      data-testid="design"
    >
      {lines.map((line, index) =>
        line.startsWith(">") ? (
          <span key={index} className="block text-muted-foreground">
            {line}
          </span>
        ) : (
          <span key={index} className="block break-all">
            {Array.from(line, (letter, i) => (
              <span key={i} className={LETTER[letter]}>
                {letter}
              </span>
            ))}
          </span>
        ),
      )}
    </pre>
  );
}
