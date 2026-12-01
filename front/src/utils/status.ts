import type {
  DocumentSummary,
  GraphStatus,
  ProcessingStatus,
  PublishState,
  VersionSummary,
} from '@/api/types';

export function isProcessingTerminal(status: ProcessingStatus): boolean {
  return status === 'completed' || status === 'failed' || status === 'cancelled';
}

export function isPublishTerminal(status: PublishState, hybrid = false): boolean {
  return !(status === 'publishing' || (!hybrid && status === 'pending'));
}

export function isGraphTerminal(status: GraphStatus): boolean {
  return !(status === 'pending' || status === 'running');
}

export function versionNeedsPolling(v: VersionSummary, skipPendingPublish = false): boolean {
  return (
    !isProcessingTerminal(v.processing_status) ||
    (v.processing_status === 'completed' && !isPublishTerminal(v.publish_state, skipPendingPublish)) ||
    !isGraphTerminal(v.graph_status)
  );
}

export function documentNeedsPolling(doc: DocumentSummary, skipPendingPublish = false): boolean {
  return doc.restore_state === 'pending' || (!doc.withdrawn && versionNeedsPolling(doc.latest_version, skipPendingPublish)) ||
    doc.metadata_sync === 'pending';
}

export function versionUploadInFlight(v: VersionSummary): boolean {
  return !isProcessingTerminal(v.processing_status) ||
    (v.processing_status === 'completed' &&
      (v.publish_state === 'publishing' || (v.number > 1 && v.publish_state === 'pending')));
}
