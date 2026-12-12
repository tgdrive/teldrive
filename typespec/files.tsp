using TypeSpec.Http;
using TypeSpec.OpenAPI;

namespace TelDrive;

enum FileKind {
  file: "file",
  folder: "folder",
}

enum FileStatus {
  active: "active",
  trashed: "trashed",
  deletionPending: "deletion_pending",
}

enum NameConflictPolicy {
  fail: "fail",
  replace: "replace",
  rename: "rename",
}

/** Move conflicts are resolved consistently throughout a folder merge. */
enum MoveConflictPolicy {
  fail: "fail",
  /** Merge folders; move replaced files to Trash. */
  replace: "replace",
  rename: "rename",
  /** Merge folders; leave matching source files in their original location. */
  skip: "skip",
}

enum FileCategory {
  archive: "archive",
  audio: "audio",
  document: "document",
  image: "image",
  video: "video",
  other: "other",
}

enum FileSearchType {
  text: "text",
  regex: "regex",
}

enum FileListScope {
  folder: "folder",
  drive: "drive",
  recursive: "recursive",
}

enum FileSort {
  name: "name",
  updatedAt: "updatedAt",
  size: "size",
  id: "id",
}

enum SortOrder {
  ascending: "asc",
  descending: "desc",
}

model FileEntry {
  id: Uuid;
  parentId?: Uuid;
  name: string;
  kind: FileKind;
  mimeType?: string;
  size?: int64;
  hash?: FileHash;
  encryption: boolean;
  status: FileStatus;
  modTime: utcDateTime;
  generation: int64;
  createdAt: utcDateTime;
  updatedAt: utcDateTime;
  /** Location path, included for drive and recursive listings. */
  parentPath?: string;
}

enum ViewerKind {
  image: "image",
  video: "video",
  audio: "audio",
  pdf: "pdf",
  ebook: "ebook",
  text: "text",
}

model FileViewState {
  fileId: Uuid;
  kind: ViewerKind;
  position: Record<unknown>;
  preferences: Record<unknown>;
  bookmarks: Record<unknown>[];
  updatedAt: utcDateTime;
}

model FileViewStateUpdate {
  kind: ViewerKind;
  position?: Record<unknown>;
  preferences?: Record<unknown>;

  @maxItems(500)
  bookmarks?: Record<unknown>[];
}

model FileListQuery {
  @query
  scope?: FileListScope = FileListScope.folder;

  @query
  parentId?: Uuid;

  /** Resolve the listing root relative to the user's drive root. */
  @query
  @maxLength(4096)
  path?: string;

  @query
  kind?: FileKind;

  @query
  status?: FileStatus = FileStatus.active;

  /** File-name search. Text search is case-insensitive; regex uses PostgreSQL-compatible regular expressions. */
  @query
  @maxLength(512)
  search?: string;

  @query
  searchType?: FileSearchType = FileSearchType.text;

  @query
  category?: FileCategory[];

  @query
  updatedAfter?: utcDateTime;

  @query
  updatedBefore?: utcDateTime;

  @query
  sort?: FileSort = FileSort.name;

  @query
  order?: SortOrder = SortOrder.ascending;

  @query
  /** Restrict results to the authenticated user's bookmarked files and folders. */
  bookmarked?: boolean = false;

  /** Restrict results by encryption: true for encrypted items only, false for non-encrypted items only. Absent returns both. */
  @query
  encrypted?: boolean;
}

model BookmarkFilesRequest {
  @minItems(1)
  @maxItems(500)
  fileIds: Uuid[];
}

model FileBulkTrashRequest {
  @minItems(1)
  @maxItems(500)
  fileIds: Uuid[];
}

model FileBulkMoveRequest {
  @minItems(1)
  @maxItems(500)
  fileIds: Uuid[];

  parentId?: Uuid;
  conflictPolicy?: MoveConflictPolicy = MoveConflictPolicy.fail;
}

model FileBulkResult {
  items: FileEntry[];
}

model FileCategoryStatistics {
  category: FileCategory;
  totalFiles: int64;
  totalSize: int64;
}

model DriveStatistics {
  totalFiles: int64;
  totalFolders: int64;
  totalBytes: int64;
  trashedFiles: int64;
  activeShares: int64;
  openUploads: int64;
}

model FolderCreateRequest {
  parentId?: Uuid;

  @minLength(1)
  @maxLength(255)
  name: string;

  conflictPolicy?: NameConflictPolicy = NameConflictPolicy.fail;
  modTime?: utcDateTime;
}

model FileUpdateRequest {
  @minLength(1)
  @maxLength(255)
  name?: string;

  modTime?: utcDateTime;
}

model FileMoveRequest {
  parentId?: Uuid;
  conflictPolicy?: MoveConflictPolicy = MoveConflictPolicy.fail;
}

model FileCopyRequest {
  parentId?: Uuid;

  @minLength(1)
  @maxLength(255)
  name?: string;

  conflictPolicy?: NameConflictPolicy = NameConflictPolicy.fail;
}

model OptionalIfMatchHeader {
  @header("If-Match")
  ifMatch?: ETag;
}

model FileMutationResponse {
  @statusCode
  statusCode: 200;

  @header("Etag")
  ETag: ETag;

  @body
  body: FileEntry;
}

model FileCreatedResponse {
  @statusCode
  statusCode: 201;

  @header("Etag")
  ETag: ETag;

  @header("Location")
  location: Uri;

  @body
  body: FileEntry;
}

model FileContentRequestOptions {
  @header("Range")
  range?: string;

  @header("If-None-Match")
  ifNoneMatch?: ETag;

  /** Force a browser download instead of inline display. */
  @query
  download?: "1";

  /** Alias for download=1. */
  @query
  d?: "1";
}

model ImageResizeOptions {
  /** WebP quality (1–100, default 85); requires w or h. */
  @query
  @minValue(1)
  @maxValue(100)
  q?: int32;

  /** Fit an image within this width in pixels (1–2048). */
  @query
  @minValue(1)
  @maxValue(2048)
  w?: int32;

  /** Fit an image within this height in pixels (1–2048). */
  @query
  @minValue(1)
  @maxValue(2048)
  h?: int32;
}

model FileContentResponse {
  @statusCode
  statusCode: 200;

  @header("Content-Length")
  contentLength: int64;

  @header("Accept-Ranges")
  acceptRanges: "bytes" | "none";

  @header("Etag")
  ETag: ETag;

  @header("Last-Modified")
  lastModified: utcDateTime;

  @header("Content-Disposition")
  contentDisposition: string;

  @body
  body: bytes;
}

model FilePartialContentResponse {
  @statusCode
  statusCode: 206;

  @header("Content-Length")
  contentLength: int64;

  @header("Content-Range")
  contentRange: string;

  @header("Accept-Ranges")
  acceptRanges: "bytes";

  @header("Etag")
  ETag: ETag;

  @header("Last-Modified")
  lastModified: utcDateTime;

  @header("Content-Disposition")
  contentDisposition: string;

  @body
  body: bytes;
}

model FileHeadResponse {
  @statusCode
  statusCode: 200;

  @header("Content-Length")
  contentLength: int64;

  @header("Accept-Ranges")
  acceptRanges: "bytes";

  @header("Etag")
  ETag: ETag;

  @header("Last-Modified")
  lastModified: utcDateTime;

  @header("Content-Disposition")
  contentDisposition: string;
}

@tag("Files")
@route("/v1/files")
@useAuth(TelDriveAuth)
namespace Files {
  /** List one folder or search within the authenticated user's drive. */
  @get
  @operationId("listFiles")
  op list(...FileCursorQuery, ...FileListQuery):
    | JsonResponse<200, CursorPage<FileEntry>>
    | ErrorResponse<401>
    | ErrorResponse<404>
    | ErrorResponse<422>;

  /** Bookmark selected active files and folders. */
  @post
  @route("/bookmarks")
  @operationId("bookmarkFiles")
  op bookmark(@body body: BookmarkFilesRequest):
    | EmptyResponse<204>
    | ErrorResponse<401>
    | ErrorResponse<404>
    | ErrorResponse<422>;

  /** Remove bookmarks from selected files and folders. */
  @delete
  @route("/bookmarks")
  @operationId("removeFileBookmarks")
  op removeBookmarks(@body body: BookmarkFilesRequest):
    | EmptyResponse<204>
    | ErrorResponse<401>;

  /** Return file or folder metadata. */
  @get
  @route("/{fileId}")
  @operationId("getFile")
  op get(@path fileId: Uuid):
    | FileMutationResponse
    | ErrorResponse<401>
    | ErrorResponse<404>;

  /** Rename a file/folder or update its modification time. */
  @patch
  @route("/{fileId}")
  @operationId("updateFile")
  op update(
    ...OptionalIfMatchHeader,
    @path fileId: Uuid,
    @body body: FileUpdateRequest,
  ):
    | FileMutationResponse
    | ErrorResponse<401>
    | ErrorResponse<404>
    | ErrorResponse<409>
    | ErrorResponse<412>
    | ErrorResponse<422>;

  /** Move a file or folder using metadata only. */
  @post
  @route("/{fileId}/move")
  @operationId("moveFile")
  op move(
    ...IdempotencyHeader,
    ...OptionalIfMatchHeader,
    @path fileId: Uuid,
    @body body: FileMoveRequest,
  ):
    | FileMutationResponse
    | ErrorResponse<401>
    | ErrorResponse<404>
    | ErrorResponse<409>
    | ErrorResponse<412>
    | ErrorResponse<422>;

  /** Copy a file or folder to another destination. */
  @post
  @route("/{fileId}/copy")
  @operationId("copyFile")
  op copy(
    ...IdempotencyHeader,
    @path fileId: Uuid,
    @body body: FileCopyRequest,
  ):
    | FileCreatedResponse
    | ErrorResponse<401>
    | ErrorResponse<404>
    | ErrorResponse<409>
    | ErrorResponse<422>;

  /** Move a file or folder to trash. */
  @delete
  @route("/{fileId}")
  @operationId("trashFile")
  op trash(@path fileId: Uuid):
    | EmptyResponse<204>
    | ErrorResponse<401>
    | ErrorResponse<404>
    | ErrorResponse<409>;

  /** Restore a trashed file or folder. */
  @post
  @route("/{fileId}/restore")
  @operationId("restoreFile")
  op restore(...IdempotencyHeader, @path fileId: Uuid):
    | FileMutationResponse
    | ErrorResponse<401>
    | ErrorResponse<404>
    | ErrorResponse<409>;

  /** Permanently delete a trashed file or folder from the catalog. */
  @delete
  @route("/{fileId}/purge")
  @operationId("purgeFile")
  op purge(@path fileId: Uuid):
    | EmptyResponse<204>
    | ErrorResponse<401>
    | ErrorResponse<404>
    | ErrorResponse<409>;

  /** Move every trashed file and folder owned by the authenticated user to deletion pending. */
  @delete
  @route("/trash")
  @operationId("cleanTrash")
  op cleanTrash(): EmptyResponse<204> | ErrorResponse<401>;

  /** Stream original content or, with w or h, return a WebP image fitted without cropping or upscaling. The omitted dimension is capped at 2048. Resizing requires authentication and cannot be combined with range or attachment requests. */
  @get
  @route("/{fileId}/content/{fileName}")
  @operationId("downloadFile")
  op download(
    ...FileContentRequestOptions,
    ...ImageResizeOptions,
    @path fileId: Uuid,
    @path fileName: string,
  ):
    | FileContentResponse
    | FilePartialContentResponse
    | EmptyResponse<304>
    | ErrorResponse<400>
    | ErrorResponse<401>
    | ErrorResponse<404>
    | ErrorResponse<413>
    | ErrorResponse<415>
    | ErrorResponse<416>
    | ErrorResponse<429>
    | ErrorResponse<503>;

  /** Return content metadata without streaming the file. */
  @head
  @route("/{fileId}/content/{fileName}")
  @operationId("headFile")
  op head(@path fileId: Uuid, @path fileName: string):
    | FileHeadResponse
    | ErrorResponse<401>
    | ErrorResponse<404>;

  /** Stream or resize file content using the legacy URL without a filename segment. */
  @get
  @route("/{fileId}/content")
  @operationId("downloadFileLegacy")
  op downloadLegacy(...FileContentRequestOptions, ...ImageResizeOptions, @path fileId: Uuid):
    | FileContentResponse
    | FilePartialContentResponse
    | EmptyResponse<304>
    | ErrorResponse<400>
    | ErrorResponse<401>
    | ErrorResponse<404>
    | ErrorResponse<413>
    | ErrorResponse<415>
    | ErrorResponse<416>
    | ErrorResponse<429>
    | ErrorResponse<503>;

  /** Return file metadata using the legacy URL without a filename segment. */
  @head
  @route("/{fileId}/content")
  @operationId("headFileLegacy")
  op headLegacy(@path fileId: Uuid):
    | FileHeadResponse
    | ErrorResponse<401>
    | ErrorResponse<404>;

  /** Return the authenticated user's synchronized viewer state for a file. */
  @get
  @route("/{fileId}/view-state")
  @operationId("getFileViewState")
  op getViewState(@path fileId: Uuid):
    | JsonResponse<200, FileViewState>
    | EmptyResponse<204>
    | ErrorResponse<401>
    | ErrorResponse<404>;

  /** Create or replace the authenticated user's synchronized viewer state. */
  @put
  @route("/{fileId}/view-state")
  @operationId("putFileViewState")
  op putViewState(@path fileId: Uuid, @body body: FileViewStateUpdate):
    | JsonResponse<200, FileViewState>
    | ErrorResponse<401>
    | ErrorResponse<404>
    | ErrorResponse<422>;

  /** Clear the authenticated user's synchronized viewer state. */
  @delete
  @route("/{fileId}/view-state")
  @operationId("deleteFileViewState")
  op deleteViewState(@path fileId: Uuid):
    | EmptyResponse<204>
    | ErrorResponse<401>;

  /** Transactionally move multiple files or folders. */
  @post
  @route("/bulk/move")
  @operationId("bulkMoveFiles")
  op bulkMove(...IdempotencyHeader, @body body: FileBulkMoveRequest):
    | JsonResponse<200, FileBulkResult>
    | ErrorResponse<401>
    | ErrorResponse<404>
    | ErrorResponse<409>
    | ErrorResponse<422>;

  /** Transactionally move multiple files or folders to trash. */
  @post
  @route("/bulk/trash")
  @operationId("bulkTrashFiles")
  op bulkTrash(...IdempotencyHeader, @body body: FileBulkTrashRequest):
    | JsonResponse<200, FileBulkResult>
    | ErrorResponse<401>
    | ErrorResponse<404>
    | ErrorResponse<409>
    | ErrorResponse<422>;

  /** Aggregate active file counts and bytes by category. */
  @get
  @route("/statistics/categories")
  @operationId("getFileCategoryStatistics")
  op categoryStatistics():
    | JsonResponse<200, FileCategoryStatistics[]>
    | ErrorResponse<401>;

  /** Aggregate drive-level counters for the authenticated user. */
  @get
  @route("/statistics/drive")
  @operationId("getDriveStatistics")
  op driveStatistics(): JsonResponse<200, DriveStatistics> | ErrorResponse<401>;
}

@tag("Folders")
@route("/v1/folders")
@useAuth(TelDriveAuth)
namespace Folders {
  @post
  @operationId("createFolder")
  op create(...IdempotencyHeader, @body body: FolderCreateRequest):
    | FileCreatedResponse
    | ErrorResponse<401>
    | ErrorResponse<404>
    | ErrorResponse<409>
    | ErrorResponse<422>;
}
