import { PackageList } from "@/components/package-list";
import { SiteHeader } from "@/components/site-header";
import { UploadPanel } from "@/components/upload-panel";

export default function Home() {
  return (
    <div className="flex flex-1 flex-col">
      <SiteHeader />

      <main className="mx-auto grid w-full max-w-5xl flex-1 content-start gap-8 px-6 py-6 roomy:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
        <div className="space-y-4">
          <div className="space-y-2">
            <h1 className="text-3xl font-semibold tracking-tight">Store a file as DNA</h1>
            <p className="max-w-prose text-muted-foreground">
              Your file is encrypted in this browser, with a key only you keep. A lab then writes it as DNA.
              Without your key, nobody can read it.
            </p>
          </div>
          <UploadPanel />
        </div>

        <aside className="space-y-5 text-sm">
          <PackageList />
          <section className="space-y-3">
            <h2 className="font-medium">What leaves this browser</h2>
            <ul className="space-y-2">
              <Row sent label="The encrypted file" note="It looks like random data." />
              <Row sent label="Its fingerprint" note="So the platform can check nothing was lost on the way." />
              <Row
                sent
                label="The file name"
                note="Sent as it is, to show in your list. Rename the file first if the name itself is confidential."
              />
              <Row label="The key" note="Never. It is written to your key file and nowhere else." />
              <Row label="Your original file" note="Never. It is encrypted inside this page." />
            </ul>
          </section>
          {/* Folded by default: worth reading once, not worth the room
              every time. <details> is the browser's own fold: it works
              with the keyboard and needs no script. */}
          <details className="rounded-lg border bg-card px-4 py-3">
            <summary className="cursor-pointer font-medium">How the encryption works</summary>
            <p className="mt-2 text-muted-foreground">
              Each file gets its own new key. Encryption hides the content and seals it: if anything changes on
              the way back, you get an error, never a damaged file.
            </p>
            <p className="mt-2 text-muted-foreground">
              AES-GCM with a 256-bit key. The encrypted file is 28 bytes longer than the original, and its
              fingerprint is a SHA-256 checksum.
            </p>
          </details>
        </aside>
      </main>
    </div>
  );
}

function Row(props: { sent?: boolean; label: string; note: string }) {
  return (
    <li className="grid grid-cols-[4.5rem_1fr] gap-x-3">
      <span
        className={
          "h-fit rounded-md px-2 py-0.5 text-center text-xs font-medium " +
          (props.sent ? "bg-secondary text-secondary-foreground" : "bg-primary text-primary-foreground")
        }
      >
        {props.sent ? "Sent" : "Stays"}
      </span>
      <span>
        <span className="font-medium">{props.label}.</span>{" "}
        <span className="text-muted-foreground">{props.note}</span>
      </span>
    </li>
  );
}
