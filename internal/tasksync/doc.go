// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

/*
Package tasksync prepares and explicitly applies a local-only rebased task candidate.

# Task sync의 clean candidate 준비

이 내부 API는 소유 writer가 고정한 입력으로 재배치 candidate를 준비하는 단계다.
운영 CLI에는 연결하지 않는다. PrepareClean은 원본을 보존하며, 별도 ApplyLocal만
명시적으로 주입한 소유권 lease 아래 task 원본 worktree·branch를 갱신한다. 원격 게시는 없다.
prepared candidate와 실제 task 동기화 완료를 구분한다.

기존 bulk worktree sync는 여러 worktree의 관계와 순서를 조정한다. 이 API는 한 task의
정확한 repository·worktree·branch·HEAD·source OID를 결속하므로 bulk sync를 감싸서
소유권 검증을 대신하지 않는다. 앱의 실행 owner·권한·영수증 검증은 caller의 책임이다.

## 지원 경계

원본에 충돌 상태를 만들기 전에 분리된 소유 scratch에서 clean replay를 시도한다.
결과는 준비된 candidate이며 원본 HEAD가 이동했다는 뜻이 아니다. 충돌이나 지원하지 않는
상태는 명시적으로 거절한다. 임의 파일 내용 선택·stash·fetch·push·trunk 통합을 하지 않는다.

내부 `PrepareWithConflicts`는 호출자가 충돌 허용 경로와 저장소 바깥의 전용 디렉터리
(권한 0700)를 명시했을 때만 분리된 scratch를 보존한다. 실제 미해결 경로가 모두 허용
범위에 속하고 원본과 source가 그대로인 경우에만,
scratch의 Git 디렉터리와 HEAD, 멈춘 커밋을 묶은 내부 checkpoint를 돌려준다.
경로 범위가 다르거나 검증에 실패하면 scratch를 보존하고 결과를 `uncertain`으로 반환한다.
기존 `PrepareClean`은 충돌 시 원복한다. 내부 `ContinueConflict`는 같은 작업공간에서
다른 복구가 실행 중이면 거절한다. 고정된 Git 상태와 충돌 외 index를 대조하고,
staged 해결만 진행한다. 다음 충돌은 새 checkpoint를 돌려준다. 완료하면 후보를
private ref에 고정하고 결과 기록 전까지 scratch를 보존한다.

내부 `CancelConflict`는 같은 작업공간 잠금에서 private tar의 쓰기·읽기·SHA-256 대조와
원본/멈춘 커밋의 private ref 고정을 마친 뒤에만 `git rebase --abort`를 호출한다.
tar는 작업 파일, raw index, rebase 상태, 변경된 index object와 manifest를 보존한다.
파일을 보존할 수 없거나 해시가 달라지면 abort하지 않는다. 원복 후에도 추적되지 않은
파일이 남으면 그것을 보존하고 `uncertain`으로 반환한다. 아카이브와 참조는 유지한다.

내부 `PreviewConflictRestore`는 호출자가 보관한 checkpoint, 아카이브 해시와 Git
참조를 확인하고 복원 파일 수와 크기를 돌려준다. `RestoreConflictArtifact`는 같은
미리보기를 재검증한 뒤 새 private 디렉터리에 파일과 인덱스 자료를 복원한다. 작업 트리나
Git 참조를 직접 갱신하지 않는다. 라이브 인덱스 적용과 CE 연결은 후속 범위다.

공유 Git 상태에는 scratch worktree 관리 자료와 새 commit object가 생긴다.
반환 candidate는 소유된 private ref로 도달 가능하게 유지하며, caller가 결과를 수용하거나
취소할 때 정확한 ref/OID의 CAS로 해제한다. 다른 ref나 사용자 자료를 대신 정리하지 않는다.

`PrepareClean`의 `PreparedCandidate`는 신규 pin 생성이 확인된 결과다. caller가 소유하는
`CandidateDescriptor`를 보존하면 `Restore`로 저장소·ref·OID를 읽기 전용으로 대조하고
`Release`로 해제할 수 있다. 생성 결과가 불명확한 ref의 관측 자료를 owned descriptor로
승격하거나 해제 권한으로 사용하면 안 된다. 이 descriptor는 공개 wire나 소유권 인증이 아니다.

경로는 실제 canonical worktree root여야 한다. symlink alias, 진행 중 Git operation,
외부 helper를 실행할 수 있는 설정과 지원하지 않는 history는 거부한다. 실행할 Git은
기존 도구 경로에서 해석해 절대 실행 파일로 고정하며 시스템 Git으로 대체하지 않는다.

ApplyLocal은 plan/candidate 해시를 대조하고 writer가 발급한 하나의 lease를 적용 전체에
유지한다. 원래 HEAD를 별도 checkpoint ref에 보존한 뒤 detached checkout, branch CAS,
HEAD 부착을 수행하며 각 변경 전후 owner Record/Check를 요구한다. 중간 실패는 uncertain으로
반환하고 checkpoint·원래 HEAD·관측한 실제 HEAD를 보존한다. 되돌리거나 자동 정리하지 않는다.
lease 종료 실패도 성공으로 처리하지 않는다. Record는 호출자의 durable journal 책임이며,
lease는 기존 caller와 진행 중 작업까지 배제한 실제 권한·generation CAS에 연결해야 한다.
해당 연결과 구버전 caller의 우회 거절을 검증하기 전에는 운영 진입점을 활성화하지 않는다.
충돌 continue/cancel·사용자 편집의 durable 보존·원격 lease 게시도 후속 범위다.

## 실행 파일 연동 (co-process)

숨김 명령 `gz-git task-sync-recovery`는 분리된 작업공간의 준비·재개·취소를 처리한다.
`gz-git capability task-sync-recovery-v1`으로 지원 여부를 확인할 수 있다. 입력은
줄 끝을 제외하고 최대 1 MiB인 JSON 한 줄과 EOF다. 작업공간, 기준 Git 커밋과 필요한
충돌 체크포인트를 받으며 중복 키·대소문자 별칭·범위 밖 경로는 실행 전 거절한다.
같은 작업공간을 대상으로 이어가기와 취소를 동시에 실행하면 후속 호출은
`checkpoint_busy` 응답을 즉시 받는다.

`--timeout`은 입력과 Git 작업의 기한을 정하며 기본은 2분이다. 응답 쓰기의 별도
기한은 5초다. 종료 0은 JSON 결과 전달을 뜻하며 Git 판정은 `outcome`으로 확인한다.
종료 2는 입력 거절, 종료 3은 결과 전달 실패이며 Git 효과가 있을 수 있다. 성공·거절
결과 모두 한 줄로 응답하며 작업 관리 기록은 호출자가 보관한다.

RunCoprocess는 숨김 명령 `gz-git task-sync-apply`의 본체다. capability는 정확히
`task-sync-apply-v1`이다. stdin·stdout은 줄 단위 JSON이고 메시지는 schema, type, plan_id,
step, sequence를 가진다. 수신은 strict decoder로 미지 필드·후속 자료·1 MiB 초과 줄을
거절한다. `begin`은 한 프로세스에 한 번이며, 제공자 요청의 sequence는 1부터 증가한다.
`ack`/`deny`는 그 요청의 plan_id·step·sequence를 그대로 되돌려야 한다. step은 기록된 마지막
단계이고 첫 기록 전에는 빈 문자열이다.

`deny`, stdin EOF, 응답 timeout, 복호화·대조 실패, 쓰기 실패는 lease 상실이다. 상실은 되돌릴
수 없고 이후 lease 호출은 입출력 없이 실패하므로 추가 Git 변경이 없다. checkpoint는 보존하고
결과는 uncertain이며, Acquire 단계의 실패만 변경 전이므로 refused다. 재실행 경로는 없다.
`begin` 실패는 종료 2(Git·lease 호출 없음), `result` 전달 실패는 종료 3이다. 그 외 판정은
종료 코드가 아니라 `result`로만 전달한다. 요청과 다른 sequence의 응답은 앞당긴 값을 포함해 모두 상실로 처리한다.

## Git 후보 적용 v2

숨김 명령 `gz-git task-sync-apply-v2`는 한 프로세스에서 하나의 로컬 적용을 수행한다.
`gz-git capability task-sync-apply-v2`로 지원 여부를 확인한다. v1 명령과 메시지 계약도
별도로 유지한다. v2는 caller의 plan ID, 세대 및 권한을 전달받지 않는다.

입출력은 LF로 끝나는 최대 1 MiB의 UTF-8 JSON 프레임이다. 모든 프레임에 `schema: 2`,
`type`, `sequence`, `step`이 필요하다. `begin`은 순번 0과 빈 단계에 `binding`,
`candidate`, `allowed_paths`, 선택적인 `protected_paths`를 담는다. binding은
`task-sync-recovery-v1`과 같은 Git 식별자를 쓰고, candidate는 로컬 private ref의
handle과 원본·source·후보 OID 및 common dir를 결속한다. 경로는 중복 없는 저장소
상대 경로다. 미지 필드, 중복 키, 대소문자 별칭, 잘못된 Git 식별자는 잠금 요청 전에 거절한다.

제공자가 보내는 순번은 1부터 증가한다. `acquire`, `check`, `record`, `close`에 대한
`ack` 또는 `deny`는 해당 단계와 순번을 그대로 돌려준다. `record`만 아래 순서대로
단계를 전진시킨다. `record`와 `result`의 증거 지문은 각각 `task-sync-apply-v2/record`,
`task-sync-apply-v2/result`로 도메인을 구분한 SHA-256이다. 해시 입력은 Go JSON
`{"Kind": ..., "Value": {"Binding": ..., "Message": ...}}`이며 `Binding`은
`task-sync-apply-v2/binding` 도메인으로 begin 본문을 해시한 값이다. `Message`의
`evidence_digest`를 빈 문자열로 두고 계산한다.

잠금 요청 전의 입력 거절은 종료 2다. 잠금 획득 실패는 `refused` 결과이며, 획득 후
잠금이 끊기면 `uncertain`으로 종료해 확인된 Git 효과와 체크포인트를 보존한다.
출력이 한 번 깨지면 도중 프레임이나 최종 결과를 다시 쓰지 않고 종료 3으로 알린다.
종료 0은 단일 `result` 전달을 뜻한다. 적용은 로컬 작업 브랜치에 한정되며 원격 갱신은
호출자의 별도 절차다.

## 적용 진행 단계와 증거

ApplyRecord.Step은 CE `syncStages`와 같은 문자열·같은 순서로 대응한다. 변환표를 두지 않는다.

| 순서 | Step | 직전 또는 직후의 Git 변경 |
|---|---|---|
| 0 | checkpoint-intent | checkpoint ref 생성 전 |
| 1 | checkpoint-created | checkpoint ref 생성 후 |
| 2 | checkout-intent | detached checkout 전 |
| 3 | checked-out | detached checkout 후 |
| 4 | branch-intent | task branch CAS 전 |
| 5 | branch-updated | task branch CAS 후 |
| 6 | attach-intent | HEAD 부착 전 |
| 7 | attached | HEAD 부착 후 |

ActualHEAD는 모든 기록에서 ApplyLocal이 Git으로 관측한 HEAD다. CE의 observeProgress가 이를
자체 관측과 대조한다. EvidenceDigest의 산출 주체는 제공자다. 입력을 직접 보는 쪽이 제공자이고
CE는 형식만 검증한 뒤 영수증에 보존한다. 값은 도메인 태그를 붙인 고정 구조체 JSON의 SHA-256이며,
record는 binding digest와 ApplyRecord 전체를, result는 binding digest·plan_id·outcome·applied·
reason·checkpoint·원래/실제/source HEAD를 결속한다. result는 step과 candidate를 결속하지 않는다. 위변조 방지 서명이 아니라 대조용 지문이다.

## 수용 조건

clean replay 결과와 source의 관계, 원본 branch/worktree 불변, 입력 drift·dirty·foreign
Git operation·경로/설정 위험의 사전 거절, 충돌 시 원본 보존을 실제 Git fixture로 검증한다.
candidate 보존과 소유 자원의 해제는 원본 task 정리와 구분한다. 결과 불확실성이나
정리 실패를 성공으로 숨기지 않는다.

검증은 저장소의 commit profile과 통합 전 full profile을 따른다. 좁은 fixture 성공은
운영 lifecycle 수용이나 설치·활성화의 증거가 아니다.
*/
package tasksync
