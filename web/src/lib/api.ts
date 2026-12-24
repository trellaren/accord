export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

export async function api<T = void>(method: string, path: string, body?: unknown): Promise<T> {
  let res: Response;
  try {
    res = await fetch("/api" + path, {
      method,
      headers: body === undefined ? undefined : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new ApiError(0, "Can't reach the server. Check your connection.");
  }
  if (res.status === 204) return undefined as T;
  const data = await res.json().catch(() => null);
  if (!res.ok) throw new ApiError(res.status, data?.error ?? "Something went wrong.");
  return data as T;
}

export const fileURL = (id: string, name = "file") => `/files/${id}/${encodeURIComponent(name)}`;

const CHUNK = 32 * 1024 * 1024;

function putChunk(id: string, offset: number, blob: Blob, onProgress: (sent: number) => void, signal?: AbortSignal) {
  // fetch() still can't report upload progress, so this uses XMLHttpRequest.
  return new Promise<{ received: number; done: boolean }>((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    const abort = () => xhr.abort();
    signal?.addEventListener("abort", abort);
    xhr.open("PUT", `/api/uploads/${id}?offset=${offset}`);
    xhr.upload.onprogress = (e) => onProgress(e.loaded);
    xhr.onloadend = () => {
      signal?.removeEventListener("abort", abort);
      let data: any = null;
      try {
        data = JSON.parse(xhr.responseText);
      } catch {
        // Handled below.
      }
      if (xhr.status === 200 && data) resolve(data);
      else reject(new ApiError(xhr.status, data?.error ?? "The upload was interrupted."));
    };
    xhr.send(blob);
  });
}

/** Uploads a file in chunks, resuming after dropped connections. Returns its id. */
export async function upload(file: File, onProgress: (fraction: number) => void = () => {}, signal?: AbortSignal): Promise<string> {
  const { id } = await api<{ id: string }>("POST", "/uploads", { name: file.name || "file", size: file.size });
  let offset = 0;
  let failures = 0;
  while (true) {
    try {
      const res = await putChunk(id, offset, file.slice(offset, offset + CHUNK), (n) => onProgress((offset + n) / file.size), signal);
      offset = res.received;
      failures = 0;
      onProgress(offset / file.size);
      if (res.done) return id;
    } catch (e) {
      if (signal?.aborted) {
        void api("DELETE", `/uploads/${id}`).catch(() => {});
        throw e;
      }
      const status = (e as ApiError).status;
      // Network errors, conflicts with a dying request and server hiccups are worth retrying.
      const retryable = status === 0 || status === 400 || status === 409 || status >= 500;
      if (!retryable || ++failures > 6) throw e;
      await new Promise((r) => setTimeout(r, 500 * 2 ** failures));
    }
  }
}
