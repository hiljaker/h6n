'use client';

import { useCallback } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { qk } from './queryKeys';
import type { Schedule } from './types';

/** Writes a mutated schedule into the detail cache and refreshes lists and on-call previews. */
export function useApplySchedule(scheduleId: string): (updated: Schedule) => void {
  const queryClient = useQueryClient();
  return useCallback(
    (updated: Schedule) => {
      queryClient.setQueryData<Schedule>(qk.schedule(scheduleId), updated);
      void queryClient.invalidateQueries({ queryKey: qk.schedules });
      void queryClient.invalidateQueries({ queryKey: qk.oncallAll });
    },
    [queryClient, scheduleId],
  );
}
