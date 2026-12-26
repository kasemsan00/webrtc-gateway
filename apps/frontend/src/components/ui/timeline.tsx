import * as React from 'react'
import { cva } from 'class-variance-authority'
import { Direction, Slot } from 'radix-ui'

import { cn } from '@/lib/utils'

type TimelineDirection = 'ltr' | 'rtl'
type TimelineOrientation = 'horizontal' | 'vertical'
type TimelineVariant = 'default' | 'alternate'
type TimelineStatus = 'completed' | 'active' | 'pending'

interface DivProps extends React.ComponentProps<'div'> {
  asChild?: boolean
}

type ItemElement = HTMLDivElement

const ROOT_NAME = 'Timeline'
const ITEM_NAME = 'TimelineItem'
const DOT_NAME = 'TimelineDot'
const CONNECTOR_NAME = 'TimelineConnector'
const CONTENT_NAME = 'TimelineContent'

const useIsomorphicLayoutEffect =
  typeof window !== 'undefined' ? React.useLayoutEffect : React.useEffect

function setRef<T>(ref: React.Ref<T> | undefined, value: T | null) {
  if (typeof ref === 'function') {
    ref(value)
  } else if (ref != null) {
    ref.current = value
  }
}

function useMergedRefs<T>(
  refA: React.Ref<T> | undefined,
  refB: React.Ref<T> | undefined,
): React.RefCallback<T> {
  return React.useCallback(
    (node: T | null) => {
      setRef(refA, node)
      setRef(refB, node)
    },
    [refA, refB],
  )
}

function getItemStatus(
  itemIndex: number,
  activeIndex?: number,
): TimelineStatus {
  if (activeIndex === undefined || itemIndex < 0) return 'pending'
  if (itemIndex < activeIndex) return 'completed'
  if (itemIndex === activeIndex) return 'active'
  return 'pending'
}

function getSortedEntries(
  entries: Array<[string, React.RefObject<ItemElement | null>]>,
) {
  return entries.sort((a, b) => {
    const elementA = a[1].current
    const elementB = b[1].current
    if (!elementA || !elementB) return 0
    const position = elementA.compareDocumentPosition(elementB)
    if (position & Node.DOCUMENT_POSITION_FOLLOWING) return -1
    if (position & Node.DOCUMENT_POSITION_PRECEDING) return 1
    return 0
  })
}

interface TimelineStoreState {
  items: Map<string, React.RefObject<ItemElement | null>>
  sortedIds: Array<string>
}

interface TimelineStore {
  subscribe: (listener: () => void) => () => void
  getSnapshot: () => TimelineStoreState
  registerItem: (id: string, ref: React.RefObject<ItemElement | null>) => void
  unregisterItem: (id: string) => void
}

function createTimelineStore(): TimelineStore {
  let state: TimelineStoreState = {
    items: new Map(),
    sortedIds: [],
  }
  const listeners = new Set<() => void>()

  function emit() {
    for (const listener of listeners) {
      listener()
    }
  }

  function rebuildSortedIds(
    items: Map<string, React.RefObject<ItemElement | null>>,
  ): Array<string> {
    return getSortedEntries(Array.from(items.entries())).map(([key]) => key)
  }

  return {
    subscribe(listener) {
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
      }
    },
    getSnapshot() {
      return state
    },
    registerItem(id, ref) {
      const items = new Map(state.items)
      items.set(id, ref)
      state = {
        items,
        sortedIds: rebuildSortedIds(items),
      }
      emit()
    },
    unregisterItem(id) {
      const items = new Map(state.items)
      items.delete(id)
      state = {
        items,
        sortedIds: rebuildSortedIds(items),
      }
      emit()
    },
  }
}

function useTimelineSelector<T>(
  store: TimelineStore,
  selector: (state: TimelineStoreState) => T,
): T {
  return React.useSyncExternalStore(
    store.subscribe,
    () => selector(store.getSnapshot()),
    () => selector(store.getSnapshot()),
  )
}

const StoreContext = React.createContext<TimelineStore | null>(null)

function useStoreContext(consumerName: string) {
  const context = React.useContext(StoreContext)
  if (!context) {
    throw new Error(`\`${consumerName}\` must be used within \`${ROOT_NAME}\``)
  }
  return context
}

interface TimelineContextValue {
  dir: TimelineDirection
  orientation: TimelineOrientation
  variant: TimelineVariant
  activeIndex?: number
}

const TimelineContext = React.createContext<TimelineContextValue | null>(null)

function useTimelineContext(consumerName: string) {
  const context = React.useContext(TimelineContext)
  if (!context) {
    throw new Error(`\`${consumerName}\` must be used within \`${ROOT_NAME}\``)
  }
  return context
}

const timelineVariants = cva(
  'relative flex [--timeline-connector-thickness:0.125rem] [--timeline-dot-size:0.875rem]',
  {
    variants: {
      orientation: {
        vertical: 'flex-col',
        horizontal: 'flex-row items-start',
      },
      variant: {
        default: '',
        alternate: '',
      },
    },
    compoundVariants: [
      {
        orientation: 'vertical',
        variant: 'default',
        class: 'gap-6',
      },
      {
        orientation: 'horizontal',
        variant: 'default',
        class: 'gap-8',
      },
      {
        orientation: 'vertical',
        variant: 'alternate',
        class: 'relative w-full gap-3',
      },
      {
        orientation: 'horizontal',
        variant: 'alternate',
        class: 'items-center gap-4',
      },
    ],
    defaultVariants: {
      orientation: 'vertical',
      variant: 'default',
    },
  },
)

interface TimelineProps extends DivProps {
  dir?: TimelineDirection
  orientation?: TimelineOrientation
  variant?: TimelineVariant
  activeIndex?: number
}

function Timeline({
  orientation = 'vertical',
  variant = 'default',
  dir: dirProp,
  activeIndex,
  asChild = false,
  className,
  ...props
}: TimelineProps) {
  const dir = Direction.useDirection(dirProp)

  const [store] = React.useState(createTimelineStore)

  const contextValue = React.useMemo<TimelineContextValue>(
    () => ({
      dir,
      orientation,
      variant,
      activeIndex,
    }),
    [dir, orientation, variant, activeIndex],
  )

  const RootPrimitive = asChild ? Slot.Root : 'div'

  return (
    <StoreContext.Provider value={store}>
      <TimelineContext.Provider value={contextValue}>
        <RootPrimitive
          role="list"
          aria-orientation={orientation}
          data-slot="timeline"
          data-orientation={orientation}
          data-variant={variant}
          dir={dir}
          {...props}
          className={cn(timelineVariants({ orientation, variant, className }))}
        />
      </TimelineContext.Provider>
    </StoreContext.Provider>
  )
}

interface TimelineItemContextValue {
  id: string
  status: TimelineStatus
  isAlternateRight: boolean
}

const TimelineItemContext =
  React.createContext<TimelineItemContextValue | null>(null)

function useTimelineItemContext(consumerName: string) {
  const context = React.useContext(TimelineItemContext)
  if (!context) {
    throw new Error(`\`${consumerName}\` must be used within \`${ITEM_NAME}\``)
  }
  return context
}

const timelineItemVariants = cva('relative flex', {
  variants: {
    orientation: {
      vertical: '',
      horizontal: '',
    },
    variant: {
      default: '',
      alternate: '',
    },
    isAlternateRight: {
      true: '',
      false: '',
    },
  },
  compoundVariants: [
    {
      orientation: 'vertical',
      variant: 'default',
      class: 'gap-3 pb-8 last:pb-0',
    },
    {
      orientation: 'horizontal',
      variant: 'default',
      class: 'flex-col gap-3',
    },
    {
      orientation: 'vertical',
      variant: 'alternate',
      isAlternateRight: false,
      class: 'w-1/2 gap-3 pr-6 pb-12 last:pb-0',
    },
    {
      orientation: 'vertical',
      variant: 'alternate',
      isAlternateRight: true,
      class: 'ml-auto w-1/2 flex-row-reverse gap-3 pb-12 pl-6 last:pb-0',
    },
    {
      orientation: 'horizontal',
      variant: 'alternate',
      class: 'grid min-w-0 grid-rows-[1fr_auto_1fr] gap-3',
    },
  ],
  defaultVariants: {
    orientation: 'vertical',
    variant: 'default',
    isAlternateRight: false,
  },
})

type TimelineItemProps = DivProps

function TimelineItem({
  asChild = false,
  className,
  id,
  ref,
  ...props
}: TimelineItemProps) {
  const { dir, orientation, variant, activeIndex } =
    useTimelineContext(ITEM_NAME)
  const store = useStoreContext(ITEM_NAME)

  const instanceId = React.useId()
  const itemId = id ?? instanceId
  const itemRef = React.useRef<ItemElement | null>(null)
  const composedRef = useMergedRefs(ref, itemRef)

  const itemIndex = useTimelineSelector(store, (state) =>
    state.sortedIds.indexOf(itemId),
  )

  const status = React.useMemo<TimelineStatus>(() => {
    return getItemStatus(itemIndex, activeIndex)
  }, [activeIndex, itemIndex])

  useIsomorphicLayoutEffect(() => {
    store.registerItem(itemId, itemRef)
    return () => {
      store.unregisterItem(itemId)
    }
  }, [itemId, store])

  const isAlternateRight = variant === 'alternate' && itemIndex % 2 === 1

  const itemContextValue = React.useMemo<TimelineItemContextValue>(
    () => ({ id: itemId, status, isAlternateRight }),
    [itemId, status, isAlternateRight],
  )

  const ItemPrimitive = asChild ? Slot.Root : 'div'

  return (
    <TimelineItemContext.Provider value={itemContextValue}>
      <ItemPrimitive
        role="listitem"
        aria-current={status === 'active' ? 'step' : undefined}
        data-slot="timeline-item"
        data-status={status}
        data-orientation={orientation}
        data-alternate-right={isAlternateRight ? '' : undefined}
        id={itemId}
        dir={dir}
        {...props}
        ref={composedRef}
        className={cn(
          timelineItemVariants({
            orientation,
            variant,
            isAlternateRight,
            className,
          }),
        )}
      />
    </TimelineItemContext.Provider>
  )
}

const timelineContentVariants = cva('flex-1', {
  variants: {
    orientation: {
      vertical: '',
      horizontal: '',
    },
    variant: {
      default: '',
      alternate: '',
    },
    isAlternateRight: {
      true: '',
      false: '',
    },
  },
  compoundVariants: [
    {
      variant: 'alternate',
      orientation: 'vertical',
      isAlternateRight: false,
      class: 'text-right',
    },
    {
      variant: 'alternate',
      orientation: 'horizontal',
      isAlternateRight: false,
      class: 'row-start-3 pt-2',
    },
    {
      variant: 'alternate',
      orientation: 'horizontal',
      isAlternateRight: true,
      class: 'row-start-1 pb-2',
    },
  ],
  defaultVariants: {
    orientation: 'vertical',
    variant: 'default',
    isAlternateRight: false,
  },
})

type TimelineContentProps = DivProps

function TimelineContent({
  asChild = false,
  className,
  ...props
}: TimelineContentProps) {
  const { variant, orientation } = useTimelineContext(CONTENT_NAME)
  const { status, isAlternateRight } = useTimelineItemContext(CONTENT_NAME)

  const ContentPrimitive = asChild ? Slot.Root : 'div'

  return (
    <ContentPrimitive
      data-slot="timeline-content"
      data-status={status}
      {...props}
      className={cn(
        timelineContentVariants({
          orientation,
          variant,
          isAlternateRight,
          className,
        }),
      )}
    />
  )
}

const timelineDotVariants = cva(
  'relative z-10 flex size-(--timeline-dot-size) shrink-0 items-center justify-center rounded-full border-2 bg-background',
  {
    variants: {
      status: {
        completed: 'border-primary',
        active: 'border-primary',
        pending: 'border-border',
      },
      orientation: {
        vertical: '',
        horizontal: '',
      },
      variant: {
        default: '',
        alternate: '',
      },
      isAlternateRight: {
        true: '',
        false: '',
      },
    },
    compoundVariants: [
      {
        variant: 'alternate',
        orientation: 'vertical',
        isAlternateRight: false,
        class:
          'absolute -right-[calc(var(--timeline-dot-size)/2-var(--timeline-connector-thickness)/2)] bg-background',
      },
      {
        variant: 'alternate',
        orientation: 'vertical',
        isAlternateRight: true,
        class:
          'absolute -left-[calc(var(--timeline-dot-size)/2-var(--timeline-connector-thickness)/2)] bg-background',
      },
      {
        variant: 'alternate',
        orientation: 'horizontal',
        class: 'row-start-2 bg-background',
      },
      {
        variant: 'alternate',
        status: 'completed',
        class: 'bg-background',
      },
      {
        variant: 'alternate',
        status: 'active',
        class: 'bg-background',
      },
    ],
    defaultVariants: {
      status: 'pending',
      orientation: 'vertical',
      variant: 'default',
      isAlternateRight: false,
    },
  },
)

type TimelineDotProps = DivProps

function TimelineDot({
  asChild = false,
  className,
  ...props
}: TimelineDotProps) {
  const { orientation, variant } = useTimelineContext(DOT_NAME)
  const { status, isAlternateRight } = useTimelineItemContext(DOT_NAME)

  const DotPrimitive = asChild ? Slot.Root : 'div'

  return (
    <DotPrimitive
      data-slot="timeline-dot"
      data-status={status}
      data-orientation={orientation}
      {...props}
      className={cn(
        timelineDotVariants({
          status,
          orientation,
          variant,
          isAlternateRight,
          className,
        }),
      )}
    />
  )
}

const timelineConnectorVariants = cva('absolute z-0', {
  variants: {
    isCompleted: {
      true: 'bg-primary',
      false: 'bg-border',
    },
    orientation: {
      vertical: '',
      horizontal: '',
    },
    variant: {
      default: '',
      alternate: '',
    },
    isAlternateRight: {
      true: '',
      false: '',
    },
  },
  compoundVariants: [
    {
      orientation: 'vertical',
      variant: 'default',
      class:
        'start-[calc(var(--timeline-dot-size)/2-var(--timeline-connector-thickness)/2)] top-3 h-[calc(100%+0.5rem)] w-(--timeline-connector-thickness)',
    },
    {
      orientation: 'horizontal',
      variant: 'default',
      class:
        'start-3 top-[calc(var(--timeline-dot-size)/2-var(--timeline-connector-thickness)/2)] h-(--timeline-connector-thickness) w-[calc(100%+0.5rem)]',
    },
    {
      orientation: 'vertical',
      variant: 'alternate',
      isAlternateRight: false,
      class:
        'top-2 -right-[calc(var(--timeline-connector-thickness)/2)] h-full w-(--timeline-connector-thickness)',
    },
    {
      orientation: 'vertical',
      variant: 'alternate',
      isAlternateRight: true,
      class:
        'top-2 -left-[calc(var(--timeline-connector-thickness)/2)] h-full w-(--timeline-connector-thickness)',
    },
    {
      orientation: 'horizontal',
      variant: 'alternate',
      class:
        'top-[calc(var(--timeline-dot-size)/2-var(--timeline-connector-thickness)/2)] left-3 row-start-2 h-(--timeline-connector-thickness) w-[calc(100%+0.5rem)]',
    },
  ],
  defaultVariants: {
    isCompleted: false,
    orientation: 'vertical',
    variant: 'default',
    isAlternateRight: false,
  },
})

interface TimelineConnectorProps extends DivProps {
  forceMount?: boolean
}

function TimelineConnector({
  asChild = false,
  forceMount,
  className,
  ...props
}: TimelineConnectorProps) {
  const { orientation, variant, activeIndex } =
    useTimelineContext(CONNECTOR_NAME)
  const { id, status, isAlternateRight } =
    useTimelineItemContext(CONNECTOR_NAME)

  const store = useStoreContext(CONNECTOR_NAME)
  const nextItemStatus = useTimelineSelector(store, (state) => {
    const currentIndex = state.sortedIds.indexOf(id)
    if (currentIndex === -1 || currentIndex === state.sortedIds.length - 1) {
      return undefined
    }
    return getItemStatus(currentIndex + 1, activeIndex)
  })

  const isLastItem = nextItemStatus === undefined

  if (!forceMount && isLastItem) return null

  const isConnectorCompleted =
    nextItemStatus === 'completed' || nextItemStatus === 'active'

  const ConnectorPrimitive = asChild ? Slot.Root : 'div'

  return (
    <ConnectorPrimitive
      aria-hidden="true"
      data-slot="timeline-connector"
      data-completed={isConnectorCompleted ? '' : undefined}
      data-status={status}
      data-orientation={orientation}
      {...props}
      className={cn(
        timelineConnectorVariants({
          isCompleted: isConnectorCompleted,
          orientation,
          variant,
          isAlternateRight,
          className,
        }),
      )}
    />
  )
}

type TimelineHeaderProps = DivProps

function TimelineHeader({
  asChild = false,
  className,
  ...props
}: TimelineHeaderProps) {
  const HeaderPrimitive = asChild ? Slot.Root : 'div'

  return (
    <HeaderPrimitive
      data-slot="timeline-header"
      {...props}
      className={cn('flex flex-col gap-1', className)}
    />
  )
}

type TimelineTitleProps = DivProps

function TimelineTitle({
  asChild = false,
  className,
  ...props
}: TimelineTitleProps) {
  const TitlePrimitive = asChild ? Slot.Root : 'div'

  return (
    <TitlePrimitive
      data-slot="timeline-title"
      {...props}
      className={cn('text-base font-medium leading-none', className)}
    />
  )
}

type TimelineDescriptionProps = DivProps

function TimelineDescription({
  asChild = false,
  className,
  ...props
}: TimelineDescriptionProps) {
  const DescriptionPrimitive = asChild ? Slot.Root : 'div'

  return (
    <DescriptionPrimitive
      data-slot="timeline-description"
      {...props}
      className={cn('text-sm text-muted-foreground', className)}
    />
  )
}

interface TimelineTimeProps extends React.ComponentProps<'time'> {
  asChild?: boolean
}

function TimelineTime({
  asChild = false,
  className,
  ...props
}: TimelineTimeProps) {
  const TimePrimitive = asChild ? Slot.Root : 'time'

  return (
    <TimePrimitive
      data-slot="timeline-time"
      {...props}
      className={cn('text-xs text-muted-foreground', className)}
    />
  )
}

export {
  Timeline,
  TimelineConnector,
  TimelineContent,
  TimelineDescription,
  TimelineDot,
  TimelineHeader,
  TimelineItem,
  TimelineTime,
  TimelineTitle,
  type TimelineConnectorProps,
  type TimelineContentProps,
  type TimelineDescriptionProps,
  type TimelineDotProps,
  type TimelineHeaderProps,
  type TimelineItemProps,
  type TimelineProps,
  type TimelineTimeProps,
  type TimelineTitleProps,
}
