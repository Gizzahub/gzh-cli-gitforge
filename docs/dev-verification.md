# DVA CI 진입점

이 저장소는 DVA의 표준 CI 계약을 사용한다. 네 개 필수 진입점의 의미와
기계 판독 증거는 [DVA 표준 CI 계약](https://github.com/ScriptonBasestar/dva/blob/fbd807dbc1effab51fed4a6b16feef31b8da4b84/docs/ci-standard.md)을
따르고, 이 문서는 저장소별 검사 선택만 설명한다. `dva.yml`의 0.6.0은 설정 형식의 하한이다.
태그 `v0.6.0`은 큐 정책을 지원하지 않는다. 로컬과 큐 워커 모두
`fbd807dbc1effab51fed4a6b16feef31b8da4b84` 또는 같은 기능을 지원하는
후속 빌드를 설치하고 이 저장소에서 `dva config validate`로 호환성을 확인한다.
버전 문자열만으로 판정하지 않는다.

- 편집과 push에는 `dva ci dev`를 사용한다. `DVA_BASE`(기본 `origin/develop`)부터 작업 트리까지 공백 오류와 변경된 Go 파일의 형식을 확인하고 CLI를 빌드한다. 별도 push 프로필은 선언하지 않는다.
- 커밋 전에는 `dva ci commit`으로 스테이징한 트리의 무결성, 공백 오류와 변경한 Go 파일의 형식을 검사한다. 두 프로필은 10초에 경고하고 30초에 종료한다.
- 공유 보드의 `TASK-NNN` 실행은 `develop` 통합 직후 CE가 이전 대상과 실제 반영된 커밋을 고정해 `integrate`를 비동기로 예약한다. `queue_required_policy: all`로 각 결과를 보존하며 큐 실행에 필요한 heavy 자원 임대를 명시한다. 카드에 연결되지 않은 일반 실행은 CE의 기본 라우팅에 따라 통합 전에 검사를 기다릴 수 있다.
- `integrate`는 품질 워크플로 계약을 확인하고 `make verify-full`을 실행한다. `full`은 같은 전체 품질 검사를 수행한다. 린트, 보안, 단위·통합·E2E 테스트와 커버리지를 포함한다. 접수 ID를 확인하고 실패나 미실행이 남아 있으면 승격하지 않는다.

`make verify-static`과 `make verify-commit`은 빠른 검사 진입점이다. 선택형
`make verify-dev`, `make verify-affected`는 영향 범위가 넓으면 전체 검사를
요구한다. 이 판정은 성공으로 간주하지 않으며 기본 커밋 경로에 적용하지 않는다.

`dva ci context`는 선택형 로컬 프로필이다. `dva manifest --json` 결과를
`ce validate context --dva-manifest - --strict --json`에 전달해 DVA 설정과 CE context의
일치 여부를 검사한다. 이 프로필은 DVA와 CE가 모두 설치된 호스트에서만 실행하며, 어느
도구라도 없거나 엄격한 검증이 실패하면 nonzero로 끝난다. 원격 GitHub workflow에는
포함하지 않아 CE 설치를 요구하지 않는다.

비교 측정 전에는 속도 개선 수치를 주장하지 않는다.

## CE parity 테스트 퇴역 — 2026-11-06

제품의 도구 비의존 개발 결정에 따라 설치된 CE를 실행하던 선택적
`test-parity` target과 전용 테스트·golden fixture를 제거했다. Make 도움말과
lint의 parity build tag도 정리했다. 과거 설계·채택·검증 기록은 Git 이력과
기존 문서에 보존하며 현재 실행 명령으로 사용하지 않는다.

이후 2026-12-05에 ADR-0083에 따라 `gz-git run` lifecycle과 CE 상태 가져오기
(`import-ce`), `observe`의 CE 집계도 제거했다. lifecycle은 task-manager가 소유하고
gz-git은 통합 provider(`integrate`)만 맡는다. 기본 quality gate의 검사 명령과
보안·커버리지 기준은 변경하지 않는다. 삭제와 Make 변경을 포함한 전체 검증은 통합 후 수행한다.
