export type {
  ImageDiagnostic,
  ImageFileEntry,
  ImageManifest,
  ImagePromptTemplate,
  ImageProvenance,
  ImageSummary,
  ImageValidateResult,
  ManifestRole,
} from "@/lib/api-types.generated";

// Stores serves POST /api/image-imports as a raw route outside /api/openapi.json.
export interface ImageArchiveUpload {
  import_id: string;
  ref: string;
  digest: string;
}
