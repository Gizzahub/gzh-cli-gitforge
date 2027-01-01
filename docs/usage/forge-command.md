# gz-git forge

Git Forge (GitHub, GitLab, Gitea) API를 통한 repository 동기화/설정 생성.

## 서브커맨드

| 커맨드            | 설명                         |
| ----------------- | ---------------------------- |
| `from`            | Forge에서 직접 clone/update  |
| `config generate` | Forge API → config 파일 생성 |
| `status`          | Repository health 진단       |
| `setup`           | Interactive 설정 마법사      |

## from

Forge API에서 organization의 모든 repo를 직접 동기화.

```bash
# GitHub
gz-git forge from \
  --provider github \
  --org myorg \
  --path ~/repos \
  --token $GITHUB_TOKEN

# GitLab (self-hosted)
gz-git forge from \
  --provider gitlab \
  --org mygroup \
  --path ~/repos \
  --base-url https://gitlab.company.com \
  --token $GITLAB_TOKEN \
  --include-subgroups

# Gitea
gz-git forge from \
  --provider gitea \
  --org myorg \
  --path ~/repos \
  --base-url https://gitea.company.com \
  --token $GITEA_TOKEN
```

### 주요 옵션

| 옵션                  | 설명                                | 기본값           |
| --------------------- | ----------------------------------- | ---------------- |
| `--provider`          | github, gitlab, gitea               | -                |
| `--org`               | Organization/Group 이름             | -                |
| `--path`              | Clone 대상 디렉토리                 | - (required)     |
| `--base-url`          | API endpoint (self-hosted)          | provider default |
| `--token`             | 인증 토큰                           | -                |
| `--clone-proto`       | Clone 프로토콜: ssh, https          | ssh              |
| `--ssh-port`          | SSH 포트 (비표준)                   | -                |
| `--include-subgroups` | GitLab 하위 그룹 포함               | false            |
| `--subgroup-mode`     | flat, nested                        | flat             |
| `--include`           | Repo name/full path regex 포함 필터 | -                |
| `--exclude`           | Repo name/full path regex 제외 필터 | -                |
| `--delete-orphans`    | 예상 밖의 최상위 Git 저장소 삭제    | false            |
| `-j, --parallel`      | 병렬 처리 수                        | 10               |
| `-n, --dry-run`       | 미리보기                            | false            |

### Name Filtering

Repository 이름 또는 forge full path (`org/repo`, `group/subgroup/repo`) 기준 regex 필터링:

```bash
# api 또는 web repo만 동기화
gz-git forge from \
  --provider github \
  --org myorg \
  --include "api|web" \
  --path ./repos

# subgroup 경로까지 포함해서 필터링
gz-git forge from \
  --provider gitlab \
  --org platform \
  --include "^platform/services/" \
  --include-subgroups \
  --path ./repos

# include 결과에서 archive repo 제외
gz-git forge from \
  --provider github \
  --org myorg \
  --include "api|web" \
  --exclude "archive" \
  --path ./repos
```

`--exclude`는 `--include`보다 우선합니다.

### Metadata Filtering

Repository metadata 기반 필터링:

| 옵션                 | 설명                    | 예시                    |
| -------------------- | ----------------------- | ----------------------- |
| `--language`         | 언어 필터 (쉼표 구분)   | `go,rust,python`        |
| `--min-stars`        | 최소 star 수            | `100`                   |
| `--max-stars`        | 최대 star 수 (0=무제한) | `10000`                 |
| `--last-push-within` | 최근 활동 기간          | `7d`, `30d`, `6M`, `1y` |

```bash
# Go repos with 100+ stars, active in last 6 months
gz-git forge from \
  --provider github \
  --org kubernetes \
  --language go \
  --min-stars 100 \
  --last-push-within 6M \
  --path ./repos

# Multiple languages
gz-git forge from \
  --provider github \
  --org facebook \
  --language typescript,javascript \
  --min-stars 50 \
  --path ./repos
```

**Provider 제한사항:**

| Provider | 언어 필터 | 비고                    |
| -------- | --------- | ----------------------- |
| GitHub   | ✅ 지원   | -                       |
| GitLab   | ⚠ 제한적  | API에서 language 미제공 |
| Gitea    | ⚠ 제한적  | SDK에서 language 미노출 |

GitLab/Gitea에서 `--language` 사용 시 경고 메시지가 표시됩니다.

### Subgroup Mode

GitLab 하위 그룹 처리 방식:

```bash
# flat: 대시로 연결 (parent-child-repo)
gz-git forge from --include-subgroups --subgroup-mode flat

# nested: 디렉토리 구조 (parent/child/repo)
gz-git forge from --include-subgroups --subgroup-mode nested
```

### Orphan Cleanup

`--delete-orphans`는 `--path` 바로 아래의 디렉토리만 검사하고, 현재 `--subgroup-mode`에서 예상하지 않는
Git 저장소를 삭제합니다. 커밋하지 않은 변경과 push하지 않은 커밋도 함께 사라지므로 먼저 `--dry-run`으로 확인하세요.
이전 이름인 `--cleanup-orphans`도 같은 동작을 하지만 더 이상 권장하지 않습니다.

- `.git`이 없는 디렉토리는 삭제하지 않고, 남긴 경로를 `Keeping '<경로>': not a git repository`로 표시합니다. 직접 만든
  폴더일 수 있기 때문입니다. 삭제하다 만 디렉토리에 `.git`이 없으면 이것도 남으므로 직접 정리해야 합니다.
- 이름이 `.`으로 시작하는 디렉토리는 삭제하지 않습니다.
- `--include` 같은 필터로 동기화에서 빠진 저장소도 forge 목록에 있으면 삭제하지 않습니다.
- nested 모드에서는 forge 목록의 저장소가 들어 있는 하위 그룹 디렉토리를 통째로 보존합니다. 그 안에 남은 orphan은
  삭제하지 않으므로 직접 정리해야 합니다.
- 예상 경로에 심볼릭 링크가 있으면 링크가 거치거나 가리키는 디렉토리도 보존합니다. 경로를 확인할 수 없으면(예: 링크 순환,
  권한 오류) 아무것도 삭제하거나 동기화하지 않고 오류로 끝납니다.
- `--path`가 어느 디렉토리인지 분명하지 않아도 오류로 끝납니다. 빈 값, `~`로 시작하는 값(shell이 확장하지 않은 경우),
  `..`이 심볼릭 링크 뒤에 와서 정리한 경로와 다른 디렉토리를 가리키는 값이 해당합니다.
- nested 모드에서는 forge 저장소와 이름이 같은 최상위 디렉토리도 보존합니다. `--include-subgroups` 없이
  받은 작업본일 수 있습니다. flat 모드로 받은 `sub-repo` 같은 저장소는 삭제합니다. flat에서 nested로 바꿀 때는
  커밋하지 않은 변경을 먼저 옮기세요.
- nested로 받은 디렉토리에 기본값인 flat 모드로 실행하면 하위 그룹 디렉토리에는 `.git`이 없으므로 안의 저장소와 함께 남습니다.

## config generate

Forge API에서 config 파일 생성 (이후 `workspace sync`로 사용).

```bash
# 기본 (compact 출력)
gz-git forge config generate \
  --provider gitlab \
  --org devbox \
  --output-file .gz-git.yaml

# 모든 필드 포함
gz-git forge config generate \
  --provider gitlab \
  --org devbox \
  --output-file .gz-git.yaml \
  --full-config

# stdout으로 출력
gz-git forge config generate --provider github --org myorg

# Metadata filtering (same options as 'forge from')
gz-git forge config generate \
  --provider github \
  --org kubernetes \
  --language go \
  --min-stars 100 \
  --last-push-within 6M \
  --output-file k8s-go-repos.yaml

# Name/full path filtering
gz-git forge config generate \
  --provider github \
  --org myorg \
  --include "api|web" \
  --exclude "archive" \
  --output-file selected-repos.yaml
```

### 생성되는 config 형식

```yaml
# .gz-git.yaml
version: 1
kind: repositories

metadata:
  name: devbox
  repository: https://gitlab.company.com/devbox

strategy: pull
parallel: 10

repositories:
  - name: project1
    url: ssh://git@gitlab.company.com:2224/devbox/project1.git
    branch: master

  - name: project2
    url: ssh://git@gitlab.company.com:2224/devbox/project2.git
    branch: develop
```

## status

Repository health 진단 (모든 remote fetch 포함).

```bash
# Config 기반
gz-git forge status -c .gz-git.yaml

# 디렉토리 스캔
gz-git forge status --path ~/repos --scan-depth 2

# 빠른 체크 (fetch 생략)
gz-git forge status --skip-fetch

# Custom timeout
gz-git forge status --timeout 60s

# 상세 출력
gz-git forge status --verbose
```

- `--path`는 그 디렉토리와 하위 디렉토리에서 저장소를 찾습니다. `--scan-depth`의 기본값은 `1`(바로 아래까지)이고 `1`보다 작으면 오류입니다.
- 이 스캔에는 `defaults.scan`의 `depth`와 `exclude` 설정이 적용되지 않습니다. 제외 설정을 따르려면 `gz-git status`를 사용합니다.
- `--config`와 `--path`가 없고, 현재 디렉토리와 `$HOME`까지의 상위 디렉토리에도 config가 없으면 현재 디렉토리를 스캔합니다.
- `--timeout 0`은 기본값 `30s`와 같습니다.

### 출력 예시

```
Using config: /home/user/mydevbox/.gz-git.yaml
✗ project3 (75ms)
⚠ project4 (76ms)
✓ project1 (80ms)
⊘ project2 (30025ms)

Checking repository health...

✗ project3                        error    3↓ behind + dirty
  → Commit or stash 2 modified files, then pull 3 commits from upstream
⚠ project4                        warning    2↑ 3↓ diverged
  → Diverged: 2 ahead, 3 behind. Use 'git pull --rebase' or 'git merge' to reconcile
✓ project1                        healthy    up-to-date
⊘ project2                        unreachable
  → Check network connection and remote URL
  ⚠  Error: fetch timeout after 30s

Summary: 1 healthy, 1 warnings, 1 errors, 1 unreachable (4 total)
Total time: 30.025s
```

저장소는 검사가 끝난 순서대로 표시됩니다.

### Health Status

| Status        | 의미                           | 권장 조치                |
| ------------- | ------------------------------ | ------------------------ |
| `healthy`     | 최신, clean                    | 없음                     |
| `warning`     | diverged/behind                | pull/rebase              |
| `error`       | dirty + behind                 | stash/commit → pull      |
| `unreachable` | 원격 연결 실패(시간 초과 포함) | 네트워크와 원격 URL 확인 |

## setup

Interactive 설정 마법사.

```bash
gz-git forge setup
```

단계별로 provider, org, 인증 등을 설정하고 config 파일 생성.

## 워크플로우 예제

### 1. 새 프로젝트 시작

```bash
# 1. Config 생성
gz-git forge config generate --provider gitlab --org myteam --output-file .gz-git.yaml

# 2. Clone
gz-git workspace sync

# 3. 상태 확인
gz-git forge status
```

### 2. 정기 동기화

```bash
#!/bin/bash
# daily-sync.sh (jq 필요)
set -euo pipefail

cd ~/mydevbox

# Health check 먼저
report=$(gz-git forge status --timeout 30s -o json)

# 먼저 확인할 저장소: 원격 확인 실패, 커밋하지 않은 수정, 추적하지 않는 파일, push하지 않은 커밋 등
# 아직 clone하지 않은 저장소(경로 없음)는 동기화가 clone하므로 제외
blocked=$(
    jq -r '.results[]
        | select((.network_status == "ok"
            and .worktree_status == "clean"
            and .untracked_files == 0
            and (.divergence_type == "none" or .divergence_type == "fast-forward")) | not)
        | [.path, .name, (.error // "worktree=\(.worktree_status) untracked=\(.untracked_files) branch=\(.divergence_type)")] | @tsv' <<<"$report" |
        while IFS=$'\t' read -r path detail; do
            if [ -e "$path" ]; then echo "$detail"; fi
        done
)

if [ -n "$blocked" ]; then
    printf '동기화하지 않음. 먼저 확인할 저장소:\n%s\n' "$blocked" >&2
    exit 1
fi

# 문제 없으면 동기화. config에 reset이 있어도 pull을 지정해 로컬 커밋과 수정을 보존
# (cleanupOrphans: true인 workspace는 예외: 아래 설명 참고)
gz-git workspace sync --strategy pull
```

- `forge status`는 문제가 있는 저장소를 찾아도 종료 코드가 `0`이므로, 종료 코드 대신 JSON 결과로 판단합니다.
- 최신이거나 뒤처지기만 한 저장소, 아직 clone하지 않은 저장소만 있을 때 동기화합니다. 그 밖의 저장소가 하나라도 있으면 전체를 동기화하지 않고 종료 코드 `1`로 끝납니다.
- `--strategy pull`을 빼지 마세요. config에 `reset`이 선언돼 있으면 이 검사로 찾지 못하는 로컬 커밋까지 지울 수 있습니다. 체크아웃하지 않은 branch의 커밋과, 원격 branch가 삭제된 branch의 커밋이 그런 경우입니다.
- forge workspace에 `sync.cleanupOrphans: true`가 있으면 정기 실행 전에 끄세요. forge 목록에 없는 Git 저장소를 `--strategy pull`이어도 확인 없이 통째로 지우므로, 커밋하지 않은 수정과 push하지 않은 커밋도 사라집니다. 지울 저장소는 이 검사에 나오지 않습니다. 정리가 필요하면 `gz-git workspace sync --dry-run`으로 대상을 확인한 뒤 직접 실행합니다. 지우지 않는 경로는 [workspace 문서](workspace-command.md)에 있습니다.
- 추적하지 않는 파일이 있는 저장소도 막습니다. `pull`은 이런 저장소를 건너뛰고도 종료 코드 `0`으로 끝나므로, 막지 않으면 뒤처진 상태를 알 수 없습니다. 남겨 둘 파일은 `.gitignore`에 추가합니다.

### 3. Profile과 함께 사용

```bash
# Profile 설정
gz-git config profile create work \
  --provider gitlab \
  --base-url https://gitlab.company.com \
  --token $WORK_TOKEN

gz-git config profile use work

# 이제 --provider, --token 생략 가능
gz-git forge from --org myteam --path ~/work
```
