'use client';

import { useMutation, useQueryClient } from '@tanstack/react-query';
import { api } from './api';
import { qk } from './queryKeys';
import { useApiError, useToast } from '@/components/overlays';

/** Acknowledge or resolve an incident and refresh every view that depends on it. */
export function useIncidentAction(action: 'ack' | 'resolve') {
  const queryClient = useQueryClient();
  const toast = useToast();
  const reportError = useApiError();

  return useMutation({
    mutationFn: (incidentId: string) =>
      action === 'ack' ? api.ackIncident(incidentId) : api.resolveIncident(incidentId),
    onSuccess: () => {
      toast.success(action === 'ack' ? 'Incident acknowledged.' : 'Incident resolved.');
    },
    onError: (error) => {
      reportError(error);
    },
    onSettled: (_data, _error, incidentId) => {
      void queryClient.invalidateQueries({ queryKey: qk.incidents });
      void queryClient.invalidateQueries({ queryKey: qk.incident(incidentId) });
      void queryClient.invalidateQueries({ queryKey: qk.incidentSummary });
    },
  });
}
