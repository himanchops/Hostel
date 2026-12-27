import { reportError } from "@/lib/reportError";
import { SHRINKABLE, shrinkImage } from "@/lib/shrinkImage";

/** The server's limit too (maxUploadSize, handlers/upload.go). */
export const MAX_UPLOAD_BYTES = 10 * 1024 * 1024;

export const FILE_TOO_LARGE = "That file is too large. The limit is 10 MB.";
export const PHOTO_UNREADABLE = "We couldn't open this photo. Choose it again, or take a new one.";
export const FILE_UNREADABLE = "We couldn't open this file. Choose it again, or pick another one.";

export type PickedFile = { file: File } | { error: string };

/**
 * Takes a file's contents the moment it is chosen, shrunk if it is a photo.
 *
 * What a file input hands over is only a pointer to a file, and a phone's
 * gallery often points at a temporary copy that is gone minutes later. Read
 * at submit, that failed as "couldn't reach the server", and every retry sent
 * the same dead pointer (Dec 2026). The file returned here lives in the page,
 * so nothing that happens to the original can lose it.
 */
export async function pickFile(chosen: File): Promise<PickedFile> {
  // A big photo is about to be shrunk; anything else goes up as it is, so
  // there is no point reading it first.
  if (!SHRINKABLE.has(chosen.type) && chosen.size > MAX_UPLOAD_BYTES) return { error: FILE_TOO_LARGE };

  let bytes: ArrayBuffer;
  try {
    bytes = await chosen.arrayBuffer();
    if (bytes.byteLength === 0) throw new Error("the chosen file is empty");
  } catch (err) {
    // Never the file's name: it can hold the tenant's.
    reportError(err, { where: "pickFile", type: chosen.type, size: chosen.size });
    return { error: chosen.type === "application/pdf" ? FILE_UNREADABLE : PHOTO_UNREADABLE };
  }

  const file = await shrinkImage(
    new File([bytes], chosen.name, { type: chosen.type, lastModified: chosen.lastModified }),
  );
  return file.size > MAX_UPLOAD_BYTES ? { error: FILE_TOO_LARGE } : { file };
}
