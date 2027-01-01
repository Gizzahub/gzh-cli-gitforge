# gz-git workspace

로컬 config 파일 기반 workspace 관리.

## 서브커맨드

| 커맨드            | 설명                           |
| ----------------- | ------------------------------ |
| `init`            | 디렉토리 스캔 → config 생성    |
| `sync`            | Config 기반 clone/update       |
| `status`          | Workspace health check         |
| `add`             | Config에 repo 추가             |
| `validate`        | Config 파일 검증               |
| `list`            | Config가 선언한 workspace 목록 |
| `generate-config` | Forge API → config 생성        |

## init

디렉토리를 스캔하여 config 파일 생성.

```bash
# 현재 디렉토리 스캔 (기본 kind: workspace)
gz-git workspace init .

# 특정 디렉토리, 깊이 지정
gz-git workspace init ~/mydevbox -d 3

# Config kind 선택 (workspace 또는 repositories)
gz-git workspace init . --kind repositories

# Sync strategy 선택 (reset, pull, rebase, fetch, skip, reclone)
gz-git workspace init . --strategy pull

# 제외 패턴
gz-git workspace init . --exclude "vendor,tmp,node_modules"

# 빈 템플릿만 생성 (스캔 없이)
gz-git workspace init . --template

# 생략된 기본값 주석 포함
gz-git workspace init . --explain-defaults

# 출력 파일 지정
gz-git workspace init . --output-file myworkspace.yaml
```

### Kind 옵션

| Kind           | 설명                 | 형식                  |
| -------------- | -------------------- | --------------------- |
| `workspace`    | 계층적 구조 (기본값) | `workspaces:` map     |
| `repositories` | 단순 목록            | `repositories:` array |

**주의**: `workspaces` (복수형)도 지원되지만 deprecated 경고가 표시됩니다.

### Strategy 옵션

| Strategy  | 설명                               |
| --------- | ---------------------------------- |
| `reset`   | git fetch + reset --hard           |
| `pull`    | git pull (기본값)                  |
| `fetch`   | git fetch만                        |
| `rebase`  | git fetch + rebase                 |
| `skip`    | 없으면 clone, 있으면 건드리지 않음 |
| `reclone` | 기존 저장소를 지우고 다시 clone    |

### 생성되는 config

**workspace (기본값)**:

```yaml
# .gz-git.yaml
version: 1
kind: workspace

metadata:
  name: mydevbox

strategy: pull
parallel: 10

workspaces:
  project1:
    path: project1
    url: git@github.com:user/project1.git

  project2:
    path: project2
    url: git@github.com:user/project2.git

  # 다른 소유자의 저장소: 최신 상태는 pull하되 push는 금지
  upstream-reference:
    path: upstream-reference
    url: https://github.com:other-owner/project.git
    access: read-only
    sync:
      strategy: pull
```

`access: read-only`는 외부·참조 저장소용 안전 계약입니다. 해당 workspace는
`--strategy` override와 관계없이 `pull`로 동기화되며, `gz-git push`와
`workspace sync --push`, `gz-git handoff end`에서는 실패가 아닌 `skipped`로
보고되어 원격 쓰기를 하지 않습니다. `gz-git cleanup branch --remote`도 원격
브랜치 삭제를 거부합니다. 이 계약은 forge/config workspace 아래의
모든 하위 저장소와 workspace 경로가 가리키는 심볼릭 링크 대상에도 적용됩니다.
절대경로 외부 workspace는 첫 동기화 때 repository-local Git config에도 계약을
기록하므로, 이후 소유 config 바깥에서 직접 실행한 push/handoff도 차단됩니다.
`access`를 생략하면 기존과 같은 `read-write` 동작입니다.

#### ad-hoc bulk push의 범위를 가르는 선언

`gz-git push`를 설정 목록 없이 디렉터리에서 그냥 실행할 때(ad-hoc 실행), 어떤
저장소가 대상에서 빠지는지를 정하는 저장소측 선언은 **두 개뿐**이고, 서로 다른
축에서 동작합니다.

| 선언                    | 축          | ad-hoc push에 대한 효과                                 |
| ----------------------- | ----------- | ------------------------------------------------------- |
| `defaults.scan.exclude` | 탐색(scan)  | 대상 목록에서 아예 빠집니다 — 상태 표시도 되지 않음     |
| `access: read-only`     | 쓰기(write) | 스캔·조회는 되지만 push와 원격 브랜치 삭제는 거부됩니다 |
| `discovery.mode`        | —           | **없음.** 어떤 명령도 이 키를 읽지 않습니다             |
| `sync.strategy`         | —           | **없음.** `workspace sync` 전용 축입니다                |

두 축을 나눠 둔 이유는 답하는 질문이 다르기 때문입니다. `defaults.scan.exclude`는
"이 디렉터리를 아예 보지 말라"이고, `access: read-only`는 "보되 쓰지는 말라"입니다.
참조용 upstream 미러는 후자여야 합니다 — 목록에서 사라지면 뒤처진 사실조차 보이지
않기 때문입니다. 반대로 매번 새로 만들어지는 임시 clone은 전자가 맞습니다.

`--exclude` regex를 매번 손으로 붙이고 있다면, 같은 regex를 그 트리를 소유한
`.gz-git.yaml`의 `defaults.scan.exclude`로 옮기세요. 플래그로 들고 다니는 선언은
셸 히스토리에만 남아서, 기억에 의존해 명령을 다시 치는 순간 사라집니다.
자세한 규칙은 [`defaults.scan.exclude`](config-command.md#%EB%A1%9C%EC%BB%AC-%EC%8A%A4%EC%BA%94-%EC%A0%9C%EC%99%B8-defaultsscanexclude)를 보세요.

> `discovery.mode`는 스키마가 받아들이고 validator가 값까지 검사하지만, 이를
> 읽는 실행 코드가 없습니다. 검증을 통과한다는 사실이 "적용된다"는 확인으로
> 읽히기 쉬우므로 여기 명시해 둡니다. push 범위를 좁히려면 위 두 키를 쓰세요.

**repositories**:

```yaml
# .gz-git.yaml (--kind repositories)
version: 1
kind: repositories

metadata:
  name: mydevbox

strategy: pull
parallel: 10

repositories:
  - name: project1
    url: git@github.com:user/project1.git
    path: project1

  - name: project2
    url: git@github.com:user/project2.git
    path: project2
```

## sync

Config 파일에 정의된 repo들을 clone/update.

`workspace sync`와 `sync`에서 `--push`, `--recurse-workspaces`, `--interactive`는
텍스트 출력에서만 사용할 수 있습니다. JSON이나 YAML과 함께 지정하면 설정 파일을
생성하거나 저장소를 변경하기 전에 종료합니다. `sync --check`도 텍스트 출력이 필요합니다.

**기본 동작**: 실행 전 미리보기를 표시한 뒤 자동으로 진행합니다.

```bash
# 기본 (미리보기 후 자동 진행)
gz-git workspace sync

# 특정 config 파일
gz-git workspace sync -c myworkspace.yaml

# 확인 프롬프트 표시
gz-git workspace sync --interactive
gz-git workspace sync -i

# 미리보기만 (실행 안 함)
gz-git workspace sync --dry-run

# 이번 실행만 모든 저장소에 pull 적용 (저장소별 strategy보다 우선)
gz-git workspace sync --strategy pull

# 출력 포맷 지정
gz-git workspace sync --format json
gz-git workspace sync --llm
```

### Preview 출력 예시

```
═══ Sync Preview ═══
Total: 12 repositories

  + 3 will be cloned (new)
  ↓ 7 will be updated
  ⊘ 2 will be skipped

Proceed with sync? (y/N)
```

#### 사라질 로컬 커밋 경고

strategy가 `reset`이나 `reclone`인 저장소에 원격에 없는 로컬 커밋이 있으면, `--dry-run` 미리보기와
실제 실행 직전 화면에 커밋 수를 표시합니다.

```
  ⚠  api-server                    2 local commits not on origin/main will be discarded by reset
```

- `reset`은 되돌릴 브랜치를 기준으로 셉니다. 설정한 브랜치 후보 중 원격에 있는 첫 브랜치이며, 설정이
  없으면 현재 브랜치를 `origin/HEAD`와 비교합니다. 다른 원격 브랜치에 push한 커밋도 이 기준 브랜치에
  없으면 셉니다.
- `reclone`은 저장소를 통째로 지우므로 모든 로컬 브랜치에서 `origin`의 어느 브랜치에도 없는 커밋을 셉니다.
- 미리보기는 fetch하지 않으므로 마지막으로 fetch한 상태와 비교합니다. 비교할 원격 브랜치가 없으면
  `could not be checked`로 표시합니다.
- 경고만 표시하며 실행 여부와 종료 코드는 바꾸지 않습니다. 실행 전에 확인하려면 `--interactive`를 쓰세요.
- `--recurse-workspaces`가 저장소 안에서 찾은 config의 저장소는 미리보기에 나오지 않습니다. 그 config를
  실행하기 직전에 같은 방식으로 세어 경고하고 바로 실행하므로, `--interactive`로도 멈출 수 없습니다.

`pull`, `fetch`, `rebase`, `skip`은 로컬 커밋을 지우지 않으므로 이 경고가 없습니다.

### Flag 동작 매트릭스

| Flags                     | Preview | Prompt | Execute    |
| ------------------------- | ------- | ------ | ---------- |
| (기본)                    | ✓       | ✗      | ✓          |
| `--interactive`           | ✓       | ✓      | 'y' 입력시 |
| `--dry-run`               | ✓       | ✗      | ✗          |
| `--dry-run --interactive` | ✓       | ✗      | ✗          |

**참고**: CI 환경 (non-TTY)에서는 interactive prompt가 비활성화됩니다.

### Integration 참여 설정

성공한 각 저장소 동기화 뒤에는 저장소 루트의 `.gz-git.yaml`에 선언한
`branch.integrationBranch` 후보 중 로컬 또는 remote-tracking ref로 존재하는 첫
브랜치를 선택하여 `workflow.integrationBranch` 로컬 Git 설정에 기록합니다. 이
설정은 `gz-git`이 기록한 소유 marker가 있는 경우에만 이후 선언 변경 또는 삭제에
맞춰 갱신·정리됩니다. 기존 수동 설정이 선언과 다르면 sync는 해당 저장소의 정책
충돌을 보고하고 덮어쓰지 않습니다. `--dry-run`은 이 설정도 바꾸지 않습니다.

일반 `git clone`은 이 동작을 가로채지 않습니다. 해당 clone을 참여 저장소로
명시하려면 선언을 확인한 뒤 직접 설정합니다.

```bash
git -C /path/to/repo config --local workflow.integrationBranch master
```

### Output Format

`workspace sync`는 다음 포맷을 지원합니다.

- `default`: 사람 친화형 미리보기/요약 출력
- `--json`: 들여쓴 전체 JSON
- `--json --compact`: 한 줄 전체 JSON
- `--llm`: 한 줄 요약 JSON

### Strategy

| Strategy  | 동작                               |
| --------- | ---------------------------------- |
| `reset`   | git fetch + reset --hard           |
| `pull`    | git pull (기본값)                  |
| `fetch`   | git fetch만                        |
| `rebase`  | git fetch + rebase                 |
| `skip`    | 없으면 clone, 있으면 건드리지 않음 |
| `reclone` | 기존 저장소를 지우고 다시 clone    |

기본값은 `pull`입니다. 커밋하지 않은 파일이 있는 저장소는 건너뜁니다. upstream이 없는 브랜치는
오류로 표시하고, 원격과 갈라진 브랜치는 git의 `pull` 설정(`pull.rebase`, `pull.ff`)을 따릅니다.
`reset`과 `reclone`은 커밋하지 않은 수정과 push하지 않은 커밋을 지우므로
필요한 저장소에만 선언하세요. 이전 버전의 기본값은 `reset`이었습니다. 원격과 똑같이 맞추려면
`strategy: reset`을 직접 적어야 합니다. `--strategy`에 모르는 값을 주면 아무 저장소도
건드리지 않고 오류로 끝납니다.

`skip`은 없는 저장소만 clone합니다. 이미 있는 저장소는 fetch, 브랜치 전환, remote 추가를 하지 않고
`--push`에서도 제외합니다. `--recurse-workspaces`를 써도 건드리지 않은 저장소 안의 config는 읽지 않으므로,
그 config에만 있는 저장소는 clone하지 않습니다.

어떤 strategy도 git 저장소가 아닌 폴더를 지우지 않습니다. 저장소를 받을 경로에 비어 있지 않은
일반 폴더가 있으면 그 경로를 밝힌 오류로 끝납니다.

`reclone`의 이전 이름인 `clone`도 계속 쓸 수 있지만, 이름을 바꾸라는 경고가 stderr에 나옵니다.

`repositories:` 목록의 저장소에는 아래에서 먼저 나온 값을 씁니다.

1. `access: read-only` workspace 아래이면 항상 `pull`
1. `--strategy`
1. 저장소 항목의 `strategy`, 그다음 `sync.strategy`
1. 그 파일의 `strategy`, `sync.strategy`, `defaults.sync.strategy` 순서
1. 상위 config의 `workspaces:` 항목으로 동기화되면 그 항목의 `sync.strategy`
1. `parent:`로 이어진 상위 파일 중 값을 선언한 가장 가까운 파일
1. 상위 config의 `workspaces:` 항목으로 동기화되면 상위 config의 `sync.strategy`,
   `defaults.sync.strategy`, `strategy` 순서
1. `pull`

`workspaces:`가 있는 config는 `sync.strategy`, `defaults.sync.strategy`, `strategy`
순서로 읽습니다. 그 파일에 값이 없으면 `parent:`로 이어진 가장 가까운 파일의 값을 씁니다.
`type: git`과 forge workspace에도 1번, 2번, 5번, 7번, 8번이 같은 순서로 적용됩니다.
이 workspace가 `type: config` workspace의 config 안에 있으면 그 config가 직접 선언한 값,
바깥 항목의 `sync.strategy`, 그 config의 `parent:`, 바깥 config의 값 순서로 찾습니다.
`type: config` workspace가 여러 단계로 중첩되면 가까운 단계부터 같은 순서를 되풀이합니다. 그래서
두 단계 이상 위에 선언한 `reset`도 적용되며, 그 저장소의 커밋하지 않은 변경과 push하지 않은 커밋을 버립니다.

한 config에서 같은 저장소가 여러 항목에 나오면 한 번만 동기화하고, 그중 하나라도
`access: read-only` 아래이면 읽기 전용으로 다룹니다. 경로가 `access: read-only`
항목의 경로 아래인 저장소도 마찬가지입니다. `url`이 없거나 `sync.recursive`가 없어서
그 항목 자체는 아무것도 동기화하지 않을 때도 적용됩니다.

config를 읽을 수 없어 읽기 전용인지 판정하지 못하면 선언한 strategy 대신 `pull`을 쓰고
경고를 표시합니다. 이때 `--push`는 그 저장소를 건너뛰며, 이전에 기록한 읽기 전용 표시도
바꾸지 않습니다.

forge workspace의 `cleanupOrphans`는 그 workspace 디렉터리 바로 아래에서 forge 목록에 없는
Git 저장소를 지웁니다. 다음 경로는 지우지 않고, 남긴 이유를 경고로 표시합니다.

- `.git`이 없는 디렉터리
- 다른 항목이 동기화하는 저장소이거나 그런 저장소가 들어 있는 디렉터리
- config에 선언된 workspace나 `repositories:` 항목이거나 그것이 들어 있는 디렉터리. 그 항목이
  아무것도 동기화하지 않거나 `enabled: false`여도 적용되며, 자동 생성된 자식 config의 목록은 선언으로 보지 않습니다.
  config workspace의 config에 있는 선언도 깊이나 `sync.recursive`와 관계없이 포함합니다.
  `parent:`에서 물려받은 `repositories:` 목록은 물려받은 config의 디렉터리와 부모 config의
  디렉터리 양쪽을 기준으로 경로를 확인합니다. 물려받은 config의 디렉터리 기준으로는 어느 config가
  자동 생성된 파일이어도 선언으로 봅니다.
  `gzh.yaml` 형식의 목록은 `workspace sync`와 `workspace status`가 쓰는 `path`(없으면 `name`)와,
  이전 버전의 `workspace status`가 찾던 `name`을 모두 선언으로 봅니다. 물려받은 config의 디렉터리
  기준으로는 `path`가 있으면 `path`만 봅니다.
- 이 workspace가 아닌 다른 항목이 `access: read-only`로 선언한 경로
- config를 읽을 수 없어 위 조건을 판정하지 못한 경로

`--recurse-workspaces`가 저장소 안에서 찾은 config에는 상위 config의 값(5번, 7번)이
적용되지 않습니다. 같은 단계에서 찾은 config의 `access: read-only`는 첫 config를 실행하기
전에 모두 읽으므로, 그중 하나를 읽을 수 없으면 나머지도 선언한 strategy 대신 `pull`을 씁니다. 더 깊은
단계에서 나중에 찾은 config의 선언은 앞에서 이미 끝난 `reset`을 되돌리지 못합니다.

`--recurse-workspaces`를 쓰면 `cleanupOrphans`의 삭제는 모든 단계의 동기화가 끝난 뒤 한 번에
실행합니다. 그래서 더 깊은 단계나 같은 단계의 다른 config가 동기화하거나 선언한 경로도
지우지 않습니다. 다음 경우에는 저장소를 모두 알 수 없으므로 아무것도 지우지 않고 이유를
표시하며, 이전에 기록한 읽기 전용 표시도 해제하지 않습니다.

- 읽지 못한 config나 목록을 조회하지 못한 workspace가 있을 때
- 받지 못했거나 동기화에 실패했거나 도중에 취소한 저장소가 있을 때
- 원격의 최신 상태로 맞추지 못한 저장소가 있을 때. 예를 들어 `reset`이 아닌 전략에서
  커밋하지 않은 파일이 있거나, `rebase`가 충돌해 취소됐거나, `fetch`만 해서 설정한 원격
  브랜치(없으면 원격의 기본 브랜치)보다 뒤처진 경우입니다.
- `skip`으로 건드리지 않은 저장소가 있을 때
- `--recursive-depth`를 넘는 등의 이유로 동기화하지 않은 config가 있을 때

이 옵션이 없으면 저장소 안의 config를 읽지 않으므로, 그 config에만 있는 선언은 삭제를 막지
못합니다.

`repositories:` 목록이 있는 파일에서 3번, 4번, 6번으로 찾은 값이 `mirror`처럼 지원하지
않는 값이거나, 값을 찾으려고 연 `parent:` 파일을 읽을 수 없거나 서로 순환하면
기본값으로 넘어가지 않고 오류로 끝납니다. `--strategy`를 주어도 마찬가지입니다.
5번과 7번의 값은 실제로 적용될 때만 검사합니다. `--recurse-workspaces`로 찾은 config의
오류는 경고로 표시하고 그 config만 건너뜁니다. 나머지 config는 계속 동기화하지만 명령은
실패 종료 코드로 끝나며, 찾은 config의 저장소를 하나라도 동기화하지 못했을 때도 같습니다.
`--recursive-depth`를 넘어 동기화하지 않은 config는 실패로 보지 않습니다.
`sync.recursive: true`인 workspace의 config에서 `workspaces:`를 읽지 못했을 때도 경고로 표시하고,
나머지를 모두 동기화한 뒤 실패 종료 코드로 끝납니다.
실행한 config의 `parent:`를 읽지 못하면 `workspaces:` 전체를 동기화하지 않습니다. 경고를 표시하고,
그 파일의 `repositories:` 목록은 동기화한 뒤 실패 종료 코드로 끝납니다. `workspaces:`가 없어 디렉터리에서 workspace를 찾다가 그 디렉터리를 읽지 못했을 때도 같습니다.
다만 그 목록의 전략을 읽지 못한 `parent:`에서 찾아야 하면 위에서 설명한 대로 아무것도 동기화하지 않고
오류로 끝납니다.

`type: config` workspace의 config가 다시 선언한 `type: config` workspace도 깊이에 상관없이
동기화합니다. `workspace status`가 보여 주는 저장소와 대상이 같습니다.

- 여러 config가 같은 저장소를 선언하면 실행한 config에 가장 가까운 선언을 따릅니다. 같은 깊이의
  config끼리 strategy, URL, branch가 다르면 그 저장소는 건드리지 않고, 선언한 위치를 모두 표시한 뒤
  실패 종료 코드로 끝납니다.
- 도중에 `access: read-only`인 항목이 하나라도 있으면 그 아래는 모두 읽기 전용입니다. `pull`만 하고
  push하거나 지우지 않습니다.
- 중첩된 config가 없거나 읽을 수 없으면 나머지를 모두 동기화한 뒤 실패 종료 코드로 끝납니다. 이때
  `cleanupOrphans`는 아무것도 지우지 않습니다.
- config가 서로 순환하거나 중첩 한도를 넘으면 저장소를 동기화하거나 훅을 실행하기 전에 오류로 끝납니다.
  실행한 config의 `configLink`는 그 전에 만들어집니다.
- 없는 config를 만들거나 `configLink`를 연결하는 것은 실행한 config가 직접 선언한 workspace뿐입니다.
  더 깊은 곳에서는 연결하지 않았다는 경고만 표시하고, 있던 파일은 그대로 둡니다.

`--recurse-workspaces`로 저장소 안에서 찾은 config에도 같은 규칙을 적용합니다. 그 config가 직접 선언한
Git 저장소와 forge workspace의 `configLink`는 연결하지만, 링크가 아닌 파일이 이미 있으면 경고를 표시하고
그 파일을 남깁니다. `type: config` workspace의 config는 연결하지도 만들지도 않습니다.
`--recurse-workspaces --dry-run`은 저장소 안에서 찾은 config를 읽지 않으므로, 그 config가 선언한
workspace는 실제 실행에서만 알 수 있습니다.

`--push`가 저장소를 하나라도 push하지 못하면 나머지를 모두 push한 뒤 실패 종료 코드로 끝납니다.
다음 저장소는 건너뛰며 실패로 보지 않습니다.

- 읽기 전용이거나, config를 읽을 수 없어 읽기 전용인지 판정하지 못한 저장소
- 커밋이 없거나 push할 커밋이 없는 저장소
- 원격 추적 브랜치가 없거나 detached HEAD인 저장소

profile의 `sync.strategy`는 `workspace sync`에 적용되지 않습니다.

## status

Workspace health check.

```bash
# 기본
gz-git workspace status

# 상세 출력
gz-git workspace status --verbose

# 특정 config
gz-git workspace status -c myworkspace.yaml

# config 대신 디렉토리 스캔
gz-git workspace status --path ~/repos --scan-depth 2
```

- `--path`는 그 디렉토리와 하위 디렉토리에서 저장소를 찾습니다. `--scan-depth`의 기본값은 `1`(바로 아래까지)이고 `1`보다 작으면 오류입니다.
- 이 스캔에는 `defaults.scan`의 `depth`와 `exclude` 설정이 적용되지 않습니다. 제외 설정을 따르려면 `gz-git status`를 사용합니다.
- `--config`와 `--path`가 없고, 현재 디렉토리와 `$HOME`까지의 상위 디렉토리에도 config가 없으면 현재 디렉토리를 스캔합니다.
- `--timeout 0`은 기본값 `30s`와 같습니다.

### 출력 예시

```
Using config: /home/user/mydevbox/.gz-git.yaml
✓ project1 (66ms)
⚠ project4 (66ms)
✓ project2 (67ms)
✗ project3 (68ms)

Checking repository health...

✓ project1                        healthy    up-to-date
⚠ project4                        warning    2↑ 3↓ diverged
  → Diverged: 2 ahead, 3 behind. Use 'git pull --rebase' or 'git merge' to reconcile
✓ project2                        healthy    up-to-date
✗ project3                        error    3↓ behind + dirty
  → Commit or stash 2 modified files, then pull 3 commits from upstream

Summary: 2 healthy, 1 warnings, 1 errors, 0 unreachable (4 total)
Total time: 69ms
```

저장소는 검사가 끝난 순서대로 표시됩니다.

## add

Config에 새 repo 추가.

```bash
# URL로 추가
gz-git workspace add https://github.com/user/newrepo.git

# 현재 디렉토리의 repo 추가
cd newrepo && gz-git workspace add --from-current

# Branch 지정
gz-git workspace add https://github.com/user/repo.git --branch develop

# 특정 config에 추가
gz-git workspace add https://github.com/user/repo.git -c myworkspace.yaml
```

## list

Config 파일이 선언한 최상위 `workspaces:` 항목을 이름순으로 보여준다. 그 파일 하나만 읽는다.
parent·하위 config, checkout, remote는 건드리지 않으므로 결과는 디스크 상태가 아니라 선언이다.
Effect 선언은 `read-only`다.

```bash
# 기본 (.gz-git.yaml 자동 탐지)
gz-git workspace list

# 특정 파일, JSON 출력
gz-git workspace list -c myworkspace.yaml --format json
```

각 항목의 필드:

- `name`: `workspaces:` map의 key
- `type`: 실효 type (`git`, `forge`, `config`). sync와 같은 규칙으로 분류하며, 알 수 없는
  type은 거부한다.
- `path`: 절대 경로. `path`가 없으면 이름을 쓰고, config 디렉토리 기준으로 해석한다.
- `url`: 항목이 선언한 URL (type과 상관없이, 선언했을 때만)
- `defaultBranch`: 항목이 선언한 `branch: master` 축약형 또는 `branch.defaultBranch`.
  선언하지 않았으면 비어 있다(표에서는 `-`). sync가 config나 parent에서 물려받아 쓰는
  branch는 표시하지 않는다.
- `access`: `read-write`(생략 시 기본값) 또는 `read-only`

JSON은 `{"config": ..., "workspaces": [...]}` 한 문서다. `config`는 `-c`를 상대 경로로 줘도
절대 경로로 보고한다. workspace가 없으면 빈 배열이다.

선언을 그대로 보여주므로 sync가 건너뛰는 항목도 목록에 나온다. 예를 들어 URL이 없는 git
항목, `sync.recursive`가 없는 config 항목, config 디렉토리 자신을 가리키는 항목, parent
config를 찾지 못한 파일의 항목이 그렇다.

kind는 `workspace validate`와 같은 기준으로 본다. 비어 있거나 `workspace`, `workspaces`,
`repositories`, `repository`가 아니면(예: clone config의 `kind: groups`) `workspaces:` key가
있어도 거부한다. 이 kind들 안에서는 `workspaces:` key가 있으면 sync처럼 `repositories:`
목록과 함께 있어도 나열한다. key가 없을 때는 다음을 거부한다. 빈 목록이 "선언 없음"으로
오해되기 때문이다.

- `kind: repositories`(또는 `repository`) 설정
- 비어 있지 않은 `repositories:` 목록만 가진 설정

## validate

Config 파일 종합 검증. 오류, 경고, 권장사항을 분류하여 표시.

```bash
# 기본 (.gz-git.yaml 자동 탐지)
gz-git workspace validate

# 특정 파일
gz-git workspace validate -c myworkspace.yaml

# 상세 출력 (모든 권장사항 포함)
gz-git workspace validate --verbose
```

### 검증 항목

**Errors (필수 수정)**:

- `kind` 필드 누락
- 잘못된 `kind` 값
- 잘못된 `strategy` 값
- Repository/Workspace 필수 필드 누락 (url)
- 중복 name 검사

**Warnings (권장 수정)**:

- Deprecated kind 사용 (`repository` → `repositories`, `workspaces` → `workspace`)
- kind와 실제 구조 불일치 (`kind: workspace`인데 `repositories:` 사용)

**Suggestions (개선 권장)**:

- `version` 필드 추가 권장
- `strategy` 필드 추가 권장

### 출력 예시

**오류가 있는 경우**:

```
Errors:
  ✗ missing 'kind' field: must be 'workspace' or 'repositories'

Suggestions:
  → Add 'kind: workspace' for hierarchical config or 'kind: repositories' for flat list
  → Add 'strategy: pull' (or reset, rebase, fetch, skip, reclone) to specify sync behavior

Found: 1 error(s)
Error: validation failed with 1 error(s)
```

**경고만 있는 경우**:

```
Warnings:
  ⚠ 'kind: repository' is deprecated, use 'kind: repositories' (plural)

Found: 1 warning(s)

✓ Configuration is valid: myconfig.yaml
```

**정상인 경우**:

```
No issues found.

✓ Configuration is valid: myconfig.yaml
```

### Kind 값

| 값             | 상태       | 설명                              |
| -------------- | ---------- | --------------------------------- |
| `workspace`    | 권장       | 계층적 구조 (`workspaces:` map)   |
| `repositories` | 권장       | 단순 목록 (`repositories:` array) |
| `workspaces`   | deprecated | `workspace` 사용 권장             |
| `repository`   | deprecated | `repositories` 사용 권장          |

### Strategy 값

| 값        | 설명                               |
| --------- | ---------------------------------- |
| `reset`   | git fetch + reset --hard           |
| `pull`    | git pull                           |
| `rebase`  | git fetch + rebase                 |
| `fetch`   | git fetch만                        |
| `skip`    | 없으면 clone, 있으면 건드리지 않음 |
| `reclone` | 기존 저장소를 지우고 다시 clone    |

## generate-config

Forge API에서 config 생성 (`forge config generate`와 동일).

```bash
gz-git workspace generate-config \
  --provider gitlab \
  --org mygroup \
  --output-file .gz-git.yaml
```

## Config 형식

### 기본 형식

```yaml
version: 1
kind: repositories

metadata:
  name: myworkspace
  description: My development workspace
  team: backend

strategy: pull
parallel: 10

repositories:
  - name: repo1
    url: git@github.com:org/repo1.git
    branch: master

  - name: repo2
    url: git@github.com:org/repo2.git
    branch: develop
    assumePresent: true  # 이미 clone됨으로 간주
```

### Forge workspace 필터

`workspaces:`에서 forge source를 사용할 때 `defaults.filter` 또는 workspace별 `includePatterns`/`excludePatterns`로 repo name/full path regex를 필터링할 수 있습니다. `excludePatterns`가 우선합니다.

```yaml
version: 1
kind: workspace

defaults:
  filter:
    include:
      - "api|web"
    exclude:
      - "archive"

workspaces:
  codes:
    path: ./codes
    source:
      provider: gitlab
      org: platform
      includeSubgroups: true
    includePatterns:
      - "^platform/services/"
```

#### 적용 범위 — forge API 목록에만 적용됩니다

`defaults.filter`는 **forge API가 돌려준 저장소 목록**을 거를 때만 쓰입니다.
`push`, `commit`, `clean`, `cleanup branch` 등 bulk 명령은 설정에 선언된 목록이
아니라 **로컬 디렉터리를 스캔**해서 대상을 정하므로, 이 키를 설정해도 그 명령들의
대상은 전혀 줄어들지 않습니다. `defaults.`라는 이름 때문에 전역 기본값으로 읽히기
쉬우니 주의하세요.

로컬 스캔에서 저장소를 빼려면 [`defaults.scan.exclude`](config-command.md#%EB%A1%9C%EC%BB%AC-%EC%8A%A4%EC%BA%94-%EC%A0%9C%EC%99%B8-defaultsscanexclude)를
사용합니다.

```yaml
defaults:
  filter:
    exclude: ["archive"]      # workspace sync 의 forge 목록에만 적용
  scan:
    exclude: ["mirror-repo"]  # 모든 bulk 명령의 로컬 스캔에 적용
```

### Repository 필드

| 필드            | 설명            | 필수         |
| --------------- | --------------- | ------------ |
| `name`          | 디렉토리 이름   | URL에서 추출 |
| `url`           | Git URL         | Yes          |
| `branch`        | Checkout branch | No           |
| `assumePresent` | Clone 스킵      | No           |
| `path`          | 상대 경로       | No           |

## 워크플로우 예제

### 새 워크스페이스 설정

```bash
# 1. 기존 repos 스캔
gz-git workspace init ~/mydevbox

# 2. 수동으로 config 편집 (필요시)
vim .gz-git.yaml

# 3. 검증
gz-git workspace validate

# 4. 동기화
gz-git workspace sync
```

### 팀 공유

```bash
# 1. Config 생성
gz-git workspace init . --output-file team-workspace.yaml

# 2. Git에 커밋
git add team-workspace.yaml
git commit -m "Add workspace config"

# 3. 팀원이 clone 후
gz-git workspace sync -c team-workspace.yaml
```

### Forge와 연동

```bash
# GitLab org에서 config 생성
gz-git workspace generate-config \
  --provider gitlab \
  --org myteam \
  --include-subgroups \
  --output-file .gz-git.yaml

# 정기 동기화
gz-git workspace sync
```

## workspace vs sync 차이

| 명령        | 용도                | 데이터 소스             |
| ----------- | ------------------- | ----------------------- |
| `workspace` | 로컬 config 관리    | `.gz-git.yaml` 파일     |
| `sync`      | Forge API 직접 호출 | GitHub/GitLab/Gitea API |

일반적인 워크플로우:

1. `forge config generate` → config 생성
1. `workspace sync` → config 기반 동기화
