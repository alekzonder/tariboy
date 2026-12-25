let opening: Promise<IDBDatabase> | undefined;

function database() {
  return (opening ??= new Promise((resolve, reject) => {
    const request = indexedDB.open("tariboy.drafts", 1);
    request.onupgradeneeded = () => request.result.createObjectStore("drafts");
    request.onerror = request.onblocked = () =>
      reject(new Error("Draft storage unavailable"));
    request.onsuccess = () => {
      const db = request.result;
      db.onversionchange = () => {
        db.close();
        opening = undefined;
      };
      resolve(db);
    };
  }));
}

async function transaction(
  mode: IDBTransactionMode,
  operation: (store: IDBObjectStore) => IDBRequest,
) {
  const db = await database();
  return new Promise<unknown>((resolve, reject) => {
    const tx = db.transaction("drafts", mode);
    const request = operation(tx.objectStore("drafts"));
    tx.oncomplete = () => resolve(request.result);
    tx.onabort = () => reject(tx.error);
  });
}

export async function readDraft(key: string[]) {
  const value = await transaction("readonly", (store) => store.get(key));
  return typeof value === "string" ? value : undefined;
}

export async function writeDraft(key: string[], text: string) {
  await transaction("readwrite", (store) =>
    text ? store.put(text, key) : store.delete(key),
  );
}

export async function updateDraft(
  key: string[],
  change: (previous: string) => string,
): Promise<string> {
  const db = await database();
  return new Promise((resolve, reject) => {
    const tx = db.transaction("drafts", "readwrite");
    const store = tx.objectStore("drafts");
    const request = store.get(key);
    let text = "";
    request.onsuccess = () => {
      try {
        text = change(typeof request.result === "string" ? request.result : "");
        if (text) store.put(text, key);
        else store.delete(key);
      } catch (error) {
        reject(error);
        tx.abort();
      }
    };
    tx.oncomplete = () => resolve(text);
    tx.onabort = () => reject(tx.error);
  });
}

export async function clearDrafts(prefix: string[]) {
  // All remaining key components are strings, which sort before arrays in IndexedDB.
  await transaction("readwrite", (store) =>
    store.delete(IDBKeyRange.bound(prefix, [...prefix, []])),
  );
}
