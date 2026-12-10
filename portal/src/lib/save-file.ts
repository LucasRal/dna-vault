/**
 * Makes the browser save some content as a file, without any server: the
 * content is turned into a Blob, the Blob gets a temporary local URL
 * (blob:...), and a link to it is clicked. Nothing leaves the machine.
 */
export function saveFile(name: string, content: string | Uint8Array<ArrayBuffer>, type: string): void {
  const url = URL.createObjectURL(new Blob([content], { type }));
  const link = document.createElement("a");
  link.href = url;
  link.download = name;
  document.body.append(link);
  link.click();
  link.remove();
  // Release the Blob once the browser has had time to start the download.
  setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

/** A size in bytes, written for people: "100 kB (100,016 bytes)". */
export function formatBytes(bytes: number): string {
  const exact = `${bytes.toLocaleString("en-US")} bytes`;
  if (bytes < 1000) return exact;
  const units = ["kB", "MB", "GB"];
  let value = bytes;
  let unit = -1;
  do {
    value /= 1000;
    unit++;
  } while (value >= 1000 && unit < units.length - 1);
  return `${value.toFixed(value < 10 ? 1 : 0)} ${units[unit]} (${exact})`;
}
